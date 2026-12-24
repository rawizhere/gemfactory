package downloader

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	wakes      int // counts wakeQueue calls
	jobs       map[string]*job
	order      []string

	fileLocks     map[string]*sync.Mutex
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

		fileLocks:     make(map[string]*sync.Mutex),
		translatePost: translate.Post,
	}
	s.cond = sync.NewCond(&s.mu)
	cfg.OnChange(s.wakeQueue)
	return s
}

// wakeQueue lets waiting jobs check for a free slot again.
func (s *Service) wakeQueue() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wakes++
	s.cond.Broadcast()
}

func (s *Service) acquireSlot(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		wakes := s.wakes
		// The setting may need a database query, so it is read unlocked.
		s.mu.Unlock()
		limit := s.cfg.Int(ctx, settings.DownloadConcurrency)
		s.mu.Lock()
		if s.activeJobs < limit {
			s.activeJobs++
			return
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
	videoID, err := videoIDFromURL(req.URL)
	if err != nil {
		return err
	}
	if req.Quality == "" && !req.HQ && !req.Shorts {
		req.Quality = "1080p"
	}
	id := clipName(videoID, req, startMs, endMs)

	s.mu.Lock()
	if j, ok := s.jobs[id]; ok {
		switch {
		case j.status == statusRunning:
			wt := watch(w)
			j.watchers = append(j.watchers, wt)
			wt.show(j.state)
			s.mu.Unlock()
			return nil
		case j.status == statusDone && !j.result.TranslationFailed && j.result.onDisk():
			state, res := j.state, j.result
			s.mu.Unlock()
			go func() {
				w.Update(state)
				w.Done(res)
			}()
			return nil
		}
	}
	// A failed job or translation, or a job whose files were cleaned up, starts over.
	j := &job{id: id, videoID: videoID, req: req, status: statusRunning, watchers: []*watching{watch(w)}}
	s.jobs[id] = j
	s.order = append(slices.DeleteFunc(s.order, func(other string) bool { return other == id }), id)
	s.mu.Unlock()

	go s.run(context.WithoutCancel(ctx), j)
	return nil
}

// jobTimeout bounds the work of one job.
const jobTimeout = time.Hour

func (s *Service) run(ctx context.Context, j *job) {
	s.setStage(j, StageQueued, "")
	s.acquireSlot(ctx)
	defer s.releaseSlot()

	// Starts after the queue wait, so a hung yt-dlp or ffmpeg cannot hold the slot forever.
	ctx, cancel := context.WithTimeout(ctx, jobTimeout)
	defer cancel()

	produce := s.produceClip
	if isPostJob(j.req) {
		produce = s.producePost
	}
	res, err := produce(ctx, j)
	if err != nil {
		s.fail(j, err)
		return
	}
	s.finish(j, res)
	s.logger.Info("job ready", slog.String("job", j.id), slog.Int("files", len(res.Media)))
}

func (s *Service) produceClip(ctx context.Context, j *job) (Result, error) {
	// Serve instantly when this exact request was produced before.
	clipPath := s.outputPathFor(j)
	if marker := readCacheHit(clipPath); marker != nil {
		return s.cachedResult(j, clipPath, marker), nil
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
	s.update(j, func(st *JobState) { st.Title, st.Hashtags = DisplayTitle(meta), AllHashtags(meta) })

	c := &clipJob{job: j, meta: meta, cookieFile: cookieFile, path: clipPath}
	// Clamp the requested interval to the real video length before any work.
	if !j.req.Full() {
		c.startMs, c.endMs, err = s.resolveSegmentBounds(ctx, meta, j.req)
		if err != nil {
			return Result{}, err
		}
		c.path = s.outputPath(j, c.startMs, c.endMs)
	}
	// Two requests past the video's end clamp to one file; the later job takes it from the cache.
	unlock := s.lockFiles(c.path)
	defer unlock()
	if marker := readCacheHit(c.path); marker != nil {
		return s.cachedResult(j, c.path, marker), nil
	}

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
	writeCacheMarker(c.path, cacheMarker{
		Title:       baseTitle,
		AltTitle:    altTitle,
		Tags:        AllHashtags(meta),
		Translation: translation,
	})
	var caption string
	if j.req.Shorts && j.req.Full() {
		caption = FormatCaption(DisplayTitle(meta), CaptionHashtags(meta))
	}
	return clipResult(c.path, caption), nil
}

// clipJob is a job with what the steps of making its file share.
type clipJob struct {
	*job
	meta           *SourceMeta
	cookieFile     string
	startMs, endMs float64 // 0-0 for the whole video
	path           string  // the output file
}

// fetchSource downloads the source into out unless it is already there.
func (s *Service) fetchSource(ctx context.Context, c *clipJob, out string) error {
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		return nil
	}
	s.setStage(c.job, StageDownload, "")
	err := s.ytdlp.download(ctx, dlOpts{req: c.req, out: out, cookie: c.cookieFile, infoPath: s.infoPath(c.videoID),
		startMs: c.startMs, endMs: c.endMs, vertical: c.meta.IsVertical(), onProgress: s.progressOf(c)})
	if err != nil {
		return fmt.Errorf("download failed: %w", err)
	}
	return nil
}

func (s *Service) progressOf(c *clipJob) func(ProgressUpdate) {
	return func(p ProgressUpdate) { s.reportProgress(c.job, p) }
}

// makeAudio writes the MP3 of the interval or of the whole video to c.path.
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
	if _, err := os.Stat(c.path); !os.IsNotExist(err) {
		return nil
	}
	rawMedia := filepath.Join(s.workbenchDir(c.videoID), c.id+"_raw.mp4")
	if err := s.fetchSource(ctx, c, rawMedia); err != nil {
		return err
	}
	s.setStage(c.job, StageReencode, "")
	if err := s.ExtractAudioMP3(ctx, rawMedia, c.path, durMS, s.progressOf(c)); err != nil {
		return fmt.Errorf("mp3 conversion failed: %w", err)
	}
	return nil
}

// makeWhole downloads the whole video to c.path; a failed re-encode leaves the file as downloaded.
func (s *Service) makeWhole(ctx context.Context, c *clipJob) error {
	if err := s.fetchSource(ctx, c, c.path); err != nil {
		return err
	}
	s.setStage(c.job, StageReencode, "")
	if finalPath, err := s.ReencodeWithSubs(ctx, c.path, "", false, 0, nil); err == nil {
		c.path = finalPath
	}
	return nil
}

// makeSegment cuts the interval to c.path, with burned-in subtitles if asked for, and names their translator.
func (s *Service) makeSegment(ctx context.Context, c *clipJob) (translation string, err error) {
	var trimmedVTT string
	if lang := c.req.SubsLang; lang != "" {
		s.setStage(c.job, StageSubtitles, lang)
		dir := s.workbenchDir(c.videoID)
		trimmedVTT, translation, err = s.subs.forClip(ctx, c.meta, subtitleRequest{
			url: c.req.URL, videoID: c.videoID, lang: lang, noLLM: c.req.SubsNoLLM, cookieFile: c.cookieFile,
			startMs: c.startMs, endMs: c.endMs,
			dir:         dir,
			outPath:     filepath.Join(dir, clipName(c.videoID, c.req, c.startMs, c.endMs)+"_trimmed.vtt"),
			onTranslate: func(detail string) { s.setStage(c.job, StageTranslate, detail) },
		})
		if err != nil {
			// User explicitly asked for subs; don't deliver a clip without them.
			return "", fmt.Errorf("subtitles unavailable (%s): %w", lang, err)
		}
		if translation != "" {
			s.update(c.job, func(st *JobState) { st.Translation = translation })
		}
	}

	if err := s.fetchSource(ctx, c, c.path); err != nil {
		return "", err
	}
	s.setStage(c.job, StageReencode, "")
	c.path, err = s.ReencodeWithSubs(ctx, c.path, trimmedVTT, c.req.GIF, c.endMs-c.startMs, s.progressOf(c))
	if err != nil {
		return "", fmt.Errorf("re-encode failed: %w", err)
	}
	return translation, nil
}

func clipResult(path, caption string) Result {
	return Result{Media: []PostMedia{{Path: path, Video: true}}, Caption: caption}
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
	return filepath.Join(s.workbenchDir(j.videoID), clipName(j.videoID, j.req, startMs, endMs)+ext)
}

// outputPathFor is the output file for the request's bounds as given (before clamping).
func (s *Service) outputPathFor(j *job) string {
	startMs, endMs, _ := j.req.Bounds() // Submit has rejected invalid bounds
	return s.outputPath(j, startMs, endMs)
}

// cachedResult serves a clip that an earlier job produced.
func (s *Service) cachedResult(j *job, clipPath string, marker *cacheMarker) Result {
	s.logger.Info("cache hit", slog.String("job", j.id), slog.String("output", clipPath))
	title := marker.Title
	if marker.AltTitle != "" {
		title = marker.AltTitle
	}
	s.update(j, func(st *JobState) {
		st.Title, st.Hashtags, st.Translation = title, marker.Tags, marker.Translation
	})
	caption := ""
	if marker.Title != "" {
		caption = FormatCaption(title, marker.Tags[:min(len(marker.Tags), 5)])
	}
	return clipResult(clipPath, caption)
}

func (s *Service) workbenchDir(videoID string) string {
	dir := filepath.Join(s.dataDir, videoID)
	_ = os.MkdirAll(dir, 0755)
	return dir
}

func (s *Service) GetStorageUsage() (totalBytes int64, fileCount int, err error) {
	s.mu.Lock()
	dir := s.dataDir
	s.mu.Unlock()

	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return 0, 0, nil
	}

	err = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if !info.IsDir() {
			totalBytes += info.Size()
			fileCount++
		}
		return nil
	})
	return totalBytes, fileCount, err
}

func (s *Service) CleanStorage() (freedBytes int64, removedFiles int, err error) {
	s.mu.Lock()
	dir := s.dataDir
	protectedVideoIDs := make(map[string]bool)
	now := time.Now()
	for _, j := range s.jobs {
		// Recently finished jobs may still be uploading their output.
		if j.videoID != "" && (j.status == statusRunning || j.status == statusDone && now.Sub(j.finishedAt) < 5*time.Minute) {
			protectedVideoIDs[j.videoID] = true
		}
	}
	s.mu.Unlock()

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
		var targetBytes int64
		var targetFiles int
		_ = filepath.Walk(targetPath, func(path string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() {
				targetBytes += info.Size()
				targetFiles++
			}
			return nil
		})
		if rmErr := os.RemoveAll(targetPath); rmErr == nil {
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
	s.mu.Unlock()

	s.logger.Info("Downloads storage cleaned",
		slog.Int64("freed_bytes", freedBytes),
		slog.Int("removed_files", removedFiles),
	)
	return freedBytes, removedFiles, nil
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

// checkFullAudioLength rejects a full track that cannot fit the upload limit at ~190 kbps (libmp3lame -q:a 2).
func checkFullAudioLength(durationSec float64, limitBytes int64) error {
	if durationSec <= 0 {
		return userError("video length is unknown (live stream?). Add start and end times")
	}
	maxSec := float64(limitBytes) * 8 / 190_000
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
