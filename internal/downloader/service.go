package downloader

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"gemfactory/internal/media"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"log/slog"

	"gemfactory/internal/format"
	"gemfactory/internal/model"
	"gemfactory/internal/settings"
	"gemfactory/internal/translate"
)

type Service struct {
	cookies model.CookieRepository
	cfg     *settings.Provider
	dataDir string
	logger  *slog.Logger

	ytdlp *ytdlp
	subs  *subtitles

	mu         sync.Mutex
	cond       *sync.Cond
	activeJobs int
	wakes      int
	jobs       map[string]*job
	order      []string

	cleanupMu     sync.Mutex
	leases        map[string]int
	shutdownCtx   context.Context
	stop          context.CancelFunc
	fileLocks     [128]sync.Mutex
	translatePost func(ctx context.Context, cfg translate.Config, text, lang string) (string, error)
}

func NewService(cookies model.CookieRepository, cfg *settings.Provider, dataDir string, logger *slog.Logger) *Service {
	yt := newYTDLP(cfg, logger)
	s := &Service{
		cookies: cookies,
		cfg:     cfg,
		dataDir: filepath.Join(dataDir, "downloads", "youtube"),
		logger:  logger,
		ytdlp:   yt,
		subs:    &subtitles{cfg: cfg, ytdlp: yt, logger: logger, wait: sleep},
		jobs:    make(map[string]*job),

		leases:        make(map[string]int),
		translatePost: translate.Post,
	}
	s.shutdownCtx, s.stop = context.WithCancel(context.Background())
	s.cond = sync.NewCond(&s.mu)
	cfg.OnChange(s.wakeQueue)
	return s
}

func (s *Service) wakeQueue() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wakes++
	s.cond.Broadcast()
}

func (s *Service) acquireSlot(ctx context.Context) error {
	stop := context.AfterFunc(ctx, s.wakeQueue)
	defer stop()
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		wakes := s.wakes
		s.mu.Unlock()
		limit := s.cfg.Int(ctx, settings.DownloadConcurrency)
		s.mu.Lock()
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.activeJobs < limit {
			s.activeJobs++
			return nil
		}
		if wakes == s.wakes {
			s.cond.Wait()
		}
	}
}

func (s *Service) releaseSlot() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activeJobs--
	s.cond.Broadcast()
}

// Submit starts a job for req, or joins the running job of the same request, and reports to w.
func (s *Service) Submit(ctx context.Context, req ClipRequest, w Watcher) error {
	startMs, endMs, err := req.Bounds()
	if err != nil {
		return err
	}
	if req.URL == "" {
		return errors.New("url is required")
	}
	if err := req.validateMode(); err != nil {
		return err
	}
	src, err := ParseMediaURL(req.URL)
	if err != nil {
		return err
	}
	req.URL = src.CanonicalURL
	videoID := src.ID
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.shutdownCtx.Err(); err != nil {
		return err
	}
	variant := settingsHash(s.GetEncodeOptions(ctx, req.SubsLang != ""), translate.ResolveConfig(ctx, s.cfg), req)
	id := clipName(videoID, req, startMs, endMs) + variant
	s.cleanupMu.Lock()
	defer s.cleanupMu.Unlock()

	s.mu.Lock()
	if j, ok := s.jobs[id]; ok && j.status == statusRunning {
		wt := watch(w)
		j.watchers = append(j.watchers, wt)
		wt.showLocked(j.state)
		s.mu.Unlock()
		return nil
	}
	s.leases[videoID]++
	j := &job{id: id, variant: variant, videoID: videoID, req: req, status: statusRunning, watchers: []*watching{watch(w)}}
	s.jobs[id] = j
	s.order = append(slices.DeleteFunc(s.order, func(other string) bool { return other == id }), id)
	s.mu.Unlock()

	go func() {
		defer s.releaseLease(videoID)
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(s.shutdownCtx, cancel)
		defer stop()
		s.run(ctx, j)
	}()
	return nil
}

const tiktokCacheVersion = "/tiktok-original"

func settingsHash(opts EncodeOptions, cfg translate.Config, req ClipRequest) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%q/%q/%q/%d", opts.CRF, opts.Preset, opts.AudioBitrate, opts.MaxFileMB)
	_, _ = fmt.Fprintf(h, "/%t/%q/%q/%q/%q", cfg.YouTubeOnly, cfg.Model, cfg.Thinking, cfg.Prompt, cfg.SourcePrefRU)
	_, _ = fmt.Fprintf(h, "/%t/%t", req.Shorts, req.NoDesc)
	if IsTikTokURL(req.URL) && !req.AudioOnly {
		_, _ = io.WriteString(h, tiktokCacheVersion)
	}
	return fmt.Sprintf("-%x", h.Sum(nil)[:8])
}

// Shutdown cancels running downloads and wakes queued jobs.
func (s *Service) Shutdown() { s.stop() }

func (s *Service) releaseLease(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.leases[id]--
	if s.leases[id] == 0 {
		delete(s.leases, id)
	}
}

// jobTimeout bounds the work of one job.
const jobTimeout = time.Hour

func (s *Service) run(ctx context.Context, j *job) {
	s.setStage(j, StageQueued, "")
	if err := s.acquireSlot(ctx); err != nil {
		s.fail(j, err)
		return
	}

	// Starts after the queue wait, so a hung yt-dlp or ffmpeg cannot hold the slot forever.
	ctx, cancel := context.WithTimeout(ctx, jobTimeout)
	defer cancel()

	produce := s.produceClip
	if isPostJob(j.req) {
		produce = s.producePost
	}
	res, err := produce(ctx, j)
	s.releaseSlot()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		s.fail(j, err)
		return
	}
	s.finish(j, res)
	s.logger.Info("job ready", slog.String("job", j.id), slog.Int("files", len(res.Media)))
}

func (s *Service) produceClip(ctx context.Context, j *job) (Result, error) {
	clipPath := s.outputPathFor(j)
	if marker := readCacheHit(clipPath); marker != nil {
		if !j.req.Full() {
			if _, _, err := s.resolveSegmentBounds(ctx, nil, j.req); err != nil {
				return Result{}, err
			}
		}
		return s.cachedResult(ctx, j, clipPath, marker)
	}
	s.setStage(j, StageMetadata, "")
	cookieFile, cleanup, err := s.prepareCookieFile(ctx, cookieDomainFor(j.req.URL))
	if err != nil {
		s.logger.Warn("cookies unavailable, continuing without", slog.Any("error", err))
	} else {
		defer cleanup()
	}

	meta, err := s.ExtractMetadata(ctx, j.req.URL, j.videoID, cookieFile)
	if err != nil {
		return Result{}, fmt.Errorf("metadata extraction failed: %w", err)
	}
	s.update(j, func(st *JobState) { st.Title, st.Hashtags = DisplayTitle(meta), HashtagsNotInTitle(meta) })

	c := &clipJob{job: j, meta: meta, cookieFile: cookieFile, path: clipPath}
	// Clamp the requested interval to the real video length before any work.
	if !j.req.Full() {
		c.startMs, c.endMs, err = s.resolveSegmentBounds(ctx, meta, j.req)
		if err != nil {
			return Result{}, err
		}
		c.path = s.outputPath(j, c.startMs, c.endMs)
	}
	unlock := s.lockFiles(c.path)
	defer unlock()
	if marker := readCacheHit(c.path); marker != nil {
		return s.cachedResult(ctx, j, c.path, marker)
	}

	stage, err := os.MkdirTemp(filepath.Dir(c.path), ".stage-*")
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	c.raw = filepath.Join(stage, "source.mp4")
	var translation string
	switch {
	case j.req.AudioOnly:
		err = s.makeAudio(ctx, c)
	case j.req.Full():
		err = s.makeWhole(ctx, c)
	default:
		translation, err = s.makeSegment(ctx, c)
	}
	if err != nil {
		return Result{}, err
	}
	if err := checkFileSize(c.path, s.telegramFileLimitBytes(ctx)); err != nil {
		return Result{}, err
	}

	baseTitle, altTitle := displayTitleParts(meta)
	tags := HashtagsNotInTitle(meta)
	writeCacheMarker(c.path, cacheMarker{Title: baseTitle, AltTitle: altTitle, Tags: tags, Translation: translation})
	return clipResult(j.req, c.path, DisplayTitle(meta), tags), nil
}

type clipJob struct {
	*job
	meta           *SourceMeta
	cookieFile     string
	startMs, endMs float64
	path, raw      string
	probe          *media.Info
}

func (s *Service) fetchSource(ctx context.Context, c *clipJob, out string) error {
	s.setStage(c.job, StageDownload, "")
	err := s.ytdlp.download(ctx, dlOpts{req: c.req, probe: &c.probe, out: out, cookie: c.cookieFile, info: c.meta.raw,
		startMs: c.startMs, endMs: c.endMs, vertical: c.meta.IsVertical(), onProgress: s.progressOf(c)})
	if err != nil {
		return fmt.Errorf("download failed: %w", err)
	}
	return nil
}

func (s *Service) progressOf(c *clipJob) func(ProgressUpdate) {
	return func(p ProgressUpdate) { s.reportProgress(c.job, p) }
}

func (s *Service) makeAudio(ctx context.Context, c *clipJob) error {
	durMS := c.endMs - c.startMs
	if c.req.Full() {
		durMS = max(c.meta.Duration*1000, 0)
		if !c.req.Shorts {
			if err := checkFullAudioLength(c.meta.Duration, s.telegramFileLimitBytes(ctx)); err != nil {
				return err
			}
		}
	}
	rawMedia := c.raw
	if err := s.fetchSource(ctx, c, rawMedia); err != nil {
		return err
	}
	s.setStage(c.job, StageReencode, "")
	if err := s.ExtractAudioMP3(ctx, rawMedia, c.path, durMS, s.progressOf(c)); err != nil {
		return fmt.Errorf("mp3 conversion failed: %w", err)
	}
	return nil
}

func (s *Service) makeWhole(ctx context.Context, c *clipJob) error {
	isTikTok := IsTikTokURL(c.req.URL)
	if isTikTok && !c.req.capsBelowFullHD() {
		err := s.makeTikTokOriginal(ctx, c)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.logger.Warn("tiktok original not usable, using yt-dlp", slog.String("job", c.id), slog.Any("error", err))
	}
	if err := s.fetchSource(ctx, c, c.raw); err != nil {
		return err
	}
	s.setStage(c.job, StageReencode, "")
	finalPath, err := s.ReencodeWithSubs(ctx, c.raw, "", false, 0, nil, nil)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.logger.Warn("re-encode failed, sending the file as downloaded", slog.String("job", c.id), slog.Any("error", err))
		finalPath = c.raw
		if isTikTok {
			finalPath = strings.TrimSuffix(c.raw, ".mp4") + "_main.mp4"
			if err := copyFirstStreams(ctx, c.raw, finalPath); err != nil {
				return err
			}
		}
	}
	return os.Rename(finalPath, c.path)
}

func (s *Service) makeSegment(ctx context.Context, c *clipJob) (translation string, err error) {
	var trimmedVTT string
	if lang := c.req.SubsLang; lang != "" {
		s.setStage(c.job, StageSubtitles, lang)
		dir := s.workbenchDir(c.videoID)
		trimmedVTT, translation, err = s.subs.forClip(ctx, c.meta, subtitleRequest{
			url: c.req.URL, videoID: c.videoID, lang: lang, noLLM: c.req.SubsNoLLM, cookieFile: c.cookieFile,
			startMs: c.startMs, endMs: c.endMs,
			dir:         dir,
			outPath:     filepath.Join(filepath.Dir(c.raw), "trimmed.vtt"),
			onTranslate: func(detail string) { s.setStage(c.job, StageTranslate, detail) },
		})
		if err != nil {
			return "", fmt.Errorf("subtitles unavailable (%s): %w", lang, err)
		}
		if translation != "" {
			s.update(c.job, func(st *JobState) { st.Translator = translation })
		}
	}

	if err := s.fetchSource(ctx, c, c.raw); err != nil {
		return "", err
	}
	s.setStage(c.job, StageReencode, "")
	final, err := s.ReencodeWithSubs(ctx, c.raw, trimmedVTT, c.req.GIF, c.endMs-c.startMs, s.progressOf(c), c.probe)
	if err != nil {
		return "", fmt.Errorf("re-encode failed: %w", err)
	}
	return translation, os.Rename(final, c.path)
}

func clipResult(req ClipRequest, path, title string, tags []string) Result {
	var caption string
	if req.Shorts && req.Full() && !req.NoDesc {
		caption = FormatCaption(title, tags[:min(len(tags), 5)])
	}
	return Result{Media: []PostMedia{{Path: path, Video: filepath.Ext(path) != ".mp3"}}, Caption: caption}
}

// clipName is the base name shared by job IDs and output files: "<id>_full<variant>" or "<id>_<start>-<end><variant>".
func clipName(videoID string, req ClipRequest, startMs, endMs float64) string {
	if req.Full() {
		return videoID + "_full" + variantSuffix(req)
	}
	return fileNameWithTimecodeVariant(videoID, startMs, endMs, variantSuffix(req))
}

// outputPath is the final file for the job's request with the given (clamped) bounds.
func (s *Service) outputPath(j *job, startMs, endMs float64) string {
	ext := ".mp4"
	if j.req.AudioOnly {
		ext = ".mp3"
	}
	return filepath.Join(s.workbenchDir(j.videoID), clipName(j.videoID, j.req, startMs, endMs)+j.variant+ext)
}

// outputPathFor is the output file for the request's bounds as given (before clamping).
func (s *Service) outputPathFor(j *job) string {
	startMs, endMs, _ := j.req.Bounds()
	return s.outputPath(j, startMs, endMs)
}

func (s *Service) cachedResult(ctx context.Context, j *job, clipPath string, marker *cacheMarker) (Result, error) {
	if err := checkFileSize(clipPath, s.telegramFileLimitBytes(ctx)); err != nil {
		return Result{}, err
	}
	s.logger.Info("cache hit", slog.String("job", j.id), slog.String("output", clipPath))
	title := marker.Title
	if marker.AltTitle != "" {
		title = marker.AltTitle
	}
	s.update(j, func(st *JobState) {
		st.Title, st.Hashtags, st.Translator = title, marker.Tags, marker.Translation
	})
	return clipResult(j.req, clipPath, title, marker.Tags), nil
}

func (s *Service) workbenchDir(videoID string) string {
	dir := filepath.Join(s.dataDir, videoID)
	_ = os.MkdirAll(dir, 0755)
	return dir
}

func diskUsage(path string) (bytes int64, files int, err error) {
	_ = filepath.Walk(path, func(_ string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			err = errors.Join(err, walkErr)
		} else if !info.IsDir() {
			bytes += info.Size()
			files++
		}
		return nil
	})
	return bytes, files, err
}

func (s *Service) GetStorageUsage() (totalBytes int64, fileCount int) {
	totalBytes, fileCount, _ = diskUsage(s.dataDir)
	return totalBytes, fileCount
}

func (s *Service) CleanStorage() (freedBytes int64, removedFiles int, err error) {
	s.cleanupMu.Lock()
	defer s.cleanupMu.Unlock()
	dir := s.dataDir
	protectedVideoIDs := s.protectedVideos()
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return 0, 0, nil
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0, err
	}

	for _, entry := range entries {
		name := entry.Name()
		if protectedVideoIDs[name] {
			s.logger.Debug("skipping protected active download directory", slog.String("video_id", name))
			continue
		}
		targetPath := filepath.Join(dir, name)
		targetBytes, targetFiles, walkErr := diskUsage(targetPath)
		if walkErr != nil {
			err = errors.Join(err, walkErr)
			continue
		}
		if rmErr := os.RemoveAll(targetPath); rmErr != nil {
			err = errors.Join(err, rmErr)
		} else {
			freedBytes += targetBytes
			removedFiles += targetFiles
		}
	}

	s.mu.Lock()
	for id, j := range s.jobs {
		if j.status != statusRunning && !protectedVideoIDs[j.videoID] {
			delete(s.jobs, id)
		}
	}
	s.order = slices.DeleteFunc(s.order, func(id string) bool { return s.jobs[id] == nil })
	s.mu.Unlock()

	s.logger.Info("Downloads storage cleaned",
		slog.Int64("freed_bytes", freedBytes),
		slog.Int("removed_files", removedFiles),
	)
	return freedBytes, removedFiles, err
}

// EncodeOptions contains video and audio encoding configuration for ffmpeg.
type EncodeOptions struct {
	CRF          string
	Preset       string
	AudioBitrate string
	MaxFileMB    int
}

// GetEncodeOptions resolves encoding options from database config with fallback to environment or defaults.
func (s *Service) GetEncodeOptions(ctx context.Context, hasSubs bool) EncodeOptions {
	crf := settings.ClipCRF
	if hasSubs {
		crf = settings.SubsCRF
	}
	return EncodeOptions{
		CRF:          s.cfg.Value(ctx, crf),
		Preset:       s.cfg.Value(ctx, settings.ClipPreset),
		AudioBitrate: s.cfg.Value(ctx, settings.ClipAudioBitrate),
		MaxFileMB:    s.cfg.Int(ctx, settings.TGFileLimitMB),
	}
}

// resolveSegmentBounds clamps the requested interval to the actual video length and enforces the duration limit.
func (s *Service) resolveSegmentBounds(ctx context.Context, meta *SourceMeta, req ClipRequest) (float64, float64, error) {
	startMs, endMs, err := req.Bounds()
	if err != nil {
		return 0, 0, err
	}
	if meta != nil && meta.Duration > 0 {
		videoEndMs := meta.Duration * 1000.0
		if startMs >= videoEndMs {
			return 0, 0, userError(fmt.Sprintf("start %s is beyond the end of the video (%s)", req.Start, FormatTimecode(videoEndMs)))
		}
		if endMs > videoEndMs {
			endMs = videoEndMs
		}
	}
	if maxDur := s.maxSegmentDuration(ctx, req.HQ); endMs-startMs > maxDur {
		return 0, 0, userError(fmt.Sprintf(
			"interval %s-%s is too long (%.0f s), maximum is %.0f seconds",
			req.Start, req.End, (endMs-startMs)/1000, maxDur/1000))
	}
	return startMs, endMs, nil
}

// maxSegmentDuration returns the max clip length in ms: 30s for HQ, 300s otherwise.
func (s *Service) maxSegmentDuration(ctx context.Context, hq bool) float64 {
	key := settings.ClipMaxDurationSeconds
	if hq {
		key = settings.ClipMaxDurationHQSeconds
	}
	return float64(s.cfg.Int(ctx, key)) * 1000
}

func (s *Service) MaxSegmentDurationSeconds(ctx context.Context, hq bool) float64 {
	return s.maxSegmentDuration(ctx, hq) / 1000
}

func (s *Service) telegramFileLimitBytes(ctx context.Context) int64 {
	return int64(s.cfg.Int(ctx, settings.TGFileLimitMB)) << 20
}

func checkFullAudioLength(durationSec float64, limitBytes int64) error {
	if durationSec <= 0 {
		return userError("video length is unknown (live stream?). Add start and end times")
	}
	maxSec := float64(limitBytes) * 8 / 192_000
	if durationSec > maxSec {
		return userError(fmt.Sprintf("video is too long for a full MP3 (%.0f s), maximum is %.0f seconds. Add start and end times", durationSec, maxSec))
	}
	return nil
}

func checkFileSize(path string, limitBytes int64) error {
	st, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("output file missing: %w", err)
	}
	if !st.Mode().IsRegular() || st.Size() == 0 {
		return errors.New("empty or invalid output file")
	}
	if st.Size() > limitBytes {
		return userError(fmt.Sprintf(
			"file is too large: %.1f MB (Telegram bot limit is %d MB). Try a shorter interval",
			float64(st.Size())/(1024*1024), limitBytes/(1024*1024)))
	}
	return nil
}

func truncate(s string, n int) string {
	return format.Truncate(s, n, "...(truncated)")
}
