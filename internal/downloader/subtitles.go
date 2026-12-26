package downloader

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gemfactory/internal/settings"
	"gemfactory/internal/translate"
)

type subtitles struct {
	cfg    *settings.Provider
	ytdlp  *ytdlp
	direct timedtext
	logger *slog.Logger
	wait   func(ctx context.Context, d time.Duration) error
}

type subtitleRequest struct {
	url, videoID   string
	lang           string
	noLLM          bool
	cookieFile     string
	startMs, endMs float64
	dir            string
	outPath        string
	onTranslate    func(detail string)
}

func (s *subtitles) forClip(ctx context.Context, meta *SourceMeta, r subtitleRequest) (path, translatedBy string, err error) {
	cfg := translate.ResolveConfig(ctx, s.cfg)
	youtubeOnly := r.noLLM || cfg.YouTubeOnly
	track, err := ResolveSubtitleTrack(meta, r.lang, cfg.SourcePrefRU, youtubeOnly)
	if err != nil {
		return "", "", err
	}

	fullVTT := filepath.Join(r.dir, "fullsubs_"+r.videoID+"."+track.SourceLang+".vtt")
	unlock := lockSharedFile(fullVTT)
	if _, err := os.Stat(fullVTT); errors.Is(err, os.ErrNotExist) {
		err = s.fetchFull(ctx, r, track, fullVTT)
		if err != nil {
			unlock()
			return "", "", err
		}
	}
	unlock()
	if _, err := os.Stat(fullVTT); err != nil {
		return "", "", fmt.Errorf("language %q: %w", track.FinalLang, errNoSubtitles)
	}

	cues, err := TrimVTTFile(fullVTT, r.startMs, r.endMs, r.outPath)
	if err != nil {
		return "", "", fmt.Errorf("failed to process subtitles: %w", err)
	}
	if cues == 0 {
		return "", "", fmt.Errorf("no subtitle cues in selected interval: %w", errNoSubtitles)
	}
	if track.TargetLang == "" {
		return r.outPath, "", nil
	}

	translatedBy, err = s.translate(ctx, cfg, meta.Title, r, track, youtubeOnly)
	if err != nil {
		s.logger.Warn("vtt translation failed",
			slog.String("target_lang", track.TargetLang),
			slog.String("video_id", r.videoID),
			slog.Any("error", err))
		return "", "", fmt.Errorf("translation into %s failed (%w)", track.TargetLang, err)
	}
	return r.outPath, translatedBy, nil
}

func (s *subtitles) translate(ctx context.Context, cfg translate.Config, title string, r subtitleRequest, track *SubtitleTrackResolution, youtubeOnly bool) (string, error) {
	if youtubeOnly {
		return s.youtubeTranslation(ctx, r, track)
	}
	r.onTranslate(track.TargetLang + " → gemini/" + cfg.Model)
	provider, err := s.translateFile(ctx, cfg, r.outPath, track, title)
	if err == nil {
		return provider, nil
	}
	s.logger.Warn("llm translation failed, falling back to youtube auto-translate",
		slog.String("video_id", r.videoID), slog.Any("error", err))
	provider, yerr := s.youtubeTranslation(ctx, r, track)
	if yerr != nil {
		return "", fmt.Errorf("%w; youtube fallback: %w", err, yerr)
	}
	return provider + "-fallback", nil
}

func (s *subtitles) fetchFull(ctx context.Context, r subtitleRequest, track *SubtitleTrackResolution, fullVTT string) error {
	base := filepath.Join(r.dir, "fullsubs_"+r.videoID)
	var dlErr error
	for attempt := 1; attempt <= subtitleDownloadAttempts; attempt++ {
		dlErr = s.direct.download(ctx, track.TrackURL, r.cookieFile, fullVTT)
		if dlErr == nil {
			return nil
		}
		// YouTube currently serves empty timedtext bodies intermittently, a repeat often works.
		s.logger.Warn("direct subtitle download attempt failed",
			slog.String("video_id", r.videoID), slog.Int("attempt", attempt),
			slog.Int("of", subtitleDownloadAttempts), slog.Any("error", dlErr))
		if attempt < subtitleDownloadAttempts {
			if err := s.wait(ctx, time.Duration(attempt)*2*time.Second); err != nil {
				return err
			}
		}
	}

	s.logger.Warn("direct subtitle download failed, falling back to yt-dlp",
		slog.String("video_id", r.videoID), slog.Any("error", dlErr))
	fbErr := s.ytdlp.subtitles(ctx, r.url, track.SourceLang, base, r.cookieFile)
	if fbErr == nil {
		return nil
	}

	if r.cookieFile != "" {
		s.logger.Warn("subtitle download with cookies failed, retrying without cookies",
			slog.String("video_id", r.videoID))
		if err := s.direct.download(ctx, track.TrackURL, "", fullVTT); err == nil {
			return nil
		}
		if err := s.ytdlp.subtitles(ctx, r.url, track.SourceLang, base, ""); err == nil {
			return nil
		}
	}
	return fmt.Errorf("failed to download subtitles: yt-dlp: %w; direct: %w", fbErr, dlErr)
}

// youtubeTranslation fetches YouTube's own auto-translation of the source track (tlang) and trims it to the clip; yt-dlp cannot stand in, it returns untranslated subtitles.
func (s *subtitles) youtubeTranslation(ctx context.Context, r subtitleRequest, track *SubtitleTrackResolution) (string, error) {
	r.onTranslate(track.TargetLang + " → youtube")
	fullVTT := filepath.Join(r.dir, "fullsubs_"+r.videoID+"."+track.SourceLang+"-"+track.TargetLang+".vtt")
	unlock := lockSharedFile(fullVTT)
	if _, err := os.Stat(fullVTT); err != nil {
		trackURL := withTranslationLang(track.TrackURL, track.TargetLang)
		derr := s.direct.download(ctx, trackURL, r.cookieFile, fullVTT)
		if derr != nil && r.cookieFile != "" {
			derr = s.direct.download(ctx, trackURL, "", fullVTT)
		}
		if derr != nil {
			unlock()
			return "", fmt.Errorf("youtube auto-translate: %w", derr)
		}
	}
	unlock()
	// Trim beside outPath and swap in only after validation, so a failure leaves the source subtitles intact.
	tmpPath := r.outPath + ".yt.tmp"
	defer func() { _ = os.Remove(tmpPath) }()
	cues, err := TrimVTTFile(fullVTT, r.startMs, r.endMs, tmpPath)
	if err != nil {
		return "", fmt.Errorf("youtube auto-translate: %w", err)
	}
	if cues == 0 || !translate.TextLooksTarget(vttTextLines(tmpPath), track.TargetLang) {
		return "", fmt.Errorf("youtube auto-translate returned no %s text", track.TargetLang)
	}
	if err := os.Rename(tmpPath, r.outPath); err != nil {
		return "", fmt.Errorf("youtube auto-translate: %w", err)
	}
	return "youtube/auto-translate", nil
}

func (s *subtitles) translateFile(ctx context.Context, cfg translate.Config, vttPath string, track *SubtitleTrackResolution, videoTitle string) (string, error) {
	data, err := os.ReadFile(vttPath)
	if err != nil {
		return "", err
	}
	cues := parseVTT(data)
	if len(cues) == 0 {
		return "", nil
	}
	// Translate physical lines separately so multi-line cues keep their line breaks.
	var texts []string
	for _, c := range cues {
		texts = append(texts, c.lines...)
	}

	translated, err := translate.Translate(ctx, cfg, texts, track.TargetLang, track.SourceLang, videoTitle)
	if err != nil {
		return "", err
	}
	s.logger.Info("subtitles translated", slog.String("model", cfg.Model), slog.Int("lines", len(texts)), slog.String("target", track.TargetLang))

	idx := 0
	for i := range cues {
		c := &cues[i]
		out := make([]string, 0, len(c.lines))
		for j := 0; j < len(c.lines) && idx < len(translated); j++ {
			t := translate.SanitizeTypography(strings.TrimSpace(translated[idx]))
			idx++
			if t == "" {
				t = c.lines[j]
			}
			out = append(out, t)
		}
		if len(out) == 0 {
			out = c.lines
		}
		c.lines = strings.Split(splitDialogueLines(strings.Join(out, "\n")), "\n")
	}
	return "gemini/" + cfg.Model, os.WriteFile(vttPath, writeVTT(cues, track.TargetLang), 0644)
}

// SubtitleTrackResolution contains the selected source track URL and whether it needs translation.
type SubtitleTrackResolution struct {
	TrackURL   string
	SourceLang string
	TargetLang string // translation target, "" if direct
	FinalLang  string
}

// ResolveSubtitleTrack uses creator-uploaded tracks only; direct when the target exists
// (for ru only when allowDirectRU is true), otherwise translation from the closest source.
func ResolveSubtitleTrack(meta *SourceMeta, requested string, sourcePref []string, allowDirectRU bool) (*SubtitleTrackResolution, error) {
	if meta == nil || len(meta.Subtitles) == 0 {
		return nil, errNoSubtitles
	}
	target := normalizeLang(requested)

	// Manual ru tracks are often YouTube machine translations, so LLM mode skips them unless allowDirectRU is true.
	if target != "ru" || allowDirectRU {
		if key := findTrack(meta.Subtitles, target); key != "" {
			return &SubtitleTrackResolution{
				TrackURL:   meta.Subtitles[key][0].URL,
				SourceLang: target,
				FinalLang:  target,
			}, nil
		}
	}

	var pref []string
	if target == "ru" {
		pref = sourcePref
	}
	src := pickSourceLang(meta, target, pref)
	key := findTrack(meta.Subtitles, src)
	if key == "" {
		return nil, errNoSubtitles
	}

	return &SubtitleTrackResolution{
		TrackURL:   meta.Subtitles[key][0].URL,
		SourceLang: src,
		TargetLang: target,
		FinalLang:  target,
	}, nil
}

func normalizeLang(lang string) string {
	l := strings.TrimSpace(lang)
	if l == "" {
		return "en"
	}
	return strings.ToLower(strings.SplitN(l, "-", 2)[0])
}

// findTrack matches an exact language key or a regional variant ("en-US" satisfies "en").
func findTrack(subs map[string][]SubtitleTrack, lang string) string {
	if v, ok := subs[lang]; ok && len(v) > 0 && v[0].URL != "" {
		return lang
	}
	keys := make([]string, 0, len(subs))
	for k := range subs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	prefix := lang + "-"
	for _, k := range keys {
		v, ok := subs[k]
		if ok && strings.HasPrefix(strings.ToLower(k), prefix) && len(v) > 0 && v[0].URL != "" {
			return k
		}
	}
	return ""
}

// pickSourceLang walks pref list, then the video's own language, then domain defaults.
func pickSourceLang(meta *SourceMeta, target string, pref []string) string {
	var cands []string
	for _, l := range pref {
		cands = append(cands, normalizeLang(l))
	}
	if meta != nil && meta.Language != "" {
		cands = append(cands, strings.ToLower(strings.SplitN(meta.Language, "-", 2)[0]))
	}
	cands = append(cands, "ko", "ja", "en")

	for _, l := range cands {
		if l != target && findTrack(meta.Subtitles, l) != "" {
			return l
		}
	}
	keys := make([]string, 0, len(meta.Subtitles))
	for k := range meta.Subtitles {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if strings.Contains(k, " ") {
			continue
		}
		if normalizeLang(k) == target {
			continue
		}
		return k
	}
	return ""
}

// lockSharedFile serializes concurrent read/write access to shared fullsubs files with refcounted cleanup.
var sharedFileLocks = struct {
	mu sync.Mutex
	m  map[string]*sharedRefLock
}{m: map[string]*sharedRefLock{}}

type sharedRefLock struct {
	mu   sync.Mutex
	refs int
}

func lockSharedFile(path string) func() {
	sharedFileLocks.mu.Lock()
	entry := sharedFileLocks.m[path]
	if entry == nil {
		entry = &sharedRefLock{}
		sharedFileLocks.m[path] = entry
	}
	entry.refs++
	sharedFileLocks.mu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		sharedFileLocks.mu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(sharedFileLocks.m, path)
		}
		sharedFileLocks.mu.Unlock()
	}
}
