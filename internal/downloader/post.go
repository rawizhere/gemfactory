package downloader

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"log/slog"

	"gemfactory/internal/translate"
)

// PostMedia is one downloaded photo or video of an Instagram/X post.
type PostMedia struct {
	Path  string `json:"path"`
	Video bool   `json:"video"`
}

// postItem is one media entry of a post before download: a direct URL, or a yt-dlp info dict for IG videos.
type postItem struct {
	video bool
	url   string
	info  json.RawMessage
}

type postSource struct {
	text  string
	items []postItem
}

// postManifest records a finished post so repeats are served from disk.
type postManifest struct {
	Title   string   `json:"title"`
	Tags    []string `json:"tags,omitempty"`
	Caption string   `json:"caption"`

	TweetText          string            `json:"tweet_text,omitempty"`
	TranslationsByLang map[string]string `json:"translations_by_lang,omitempty"`

	Items []struct {
		Name  string `json:"name"`
		Video bool   `json:"video"`
	} `json:"items"`
}

// isPostJob routes whole-post requests to runPost; intervals and /mp3 keep the regular yt-dlp path.
func isPostJob(req ClipRequest) bool {
	return IsPostURL(req.URL) && !req.AudioOnly && req.Start == "" && req.End == ""
}

func (s *Service) runPost(ctx context.Context, job *Job) {
	if media, caption, ok := s.preparePost(ctx, job); ok {
		s.finishPost(job, media, caption)
	}
}

func (s *Service) preparePost(ctx context.Context, job *Job) (media []PostMedia, caption string, ok bool) {
	unlock := s.lockPostFiles(job.VideoID)
	defer unlock()

	dir := s.workbenchDir(job.VideoID)
	manifestPath := filepath.Join(dir, job.VideoID+"_post.json")
	isTweet := tweetID(job.Request.URL) != ""
	m, media := readPostManifest(manifestPath)
	if m != nil && (!isTweet || !m.predatesTweetText()) {
		s.logger.Info("post cache hit", slog.String("job", job.ID))
		s.reportStage(job, StageMetadata, m.Title)
		if cbs := s.callbacksOf(job); cbs != nil && cbs.OnHashtags != nil && len(m.Tags) > 0 {
			cbs.OnHashtags(m.Tags)
		}
		return media, s.captionInRequestedLang(ctx, job, manifestPath, m), true
	}

	s.setStatus(job, StatusDownloading)
	s.reportStage(job, StageMetadata, "")

	cookieFile, cleanup, err := s.prepareCookieFile(ctx, cookieDomainFor(job.Request.URL))
	if err == nil {
		defer cleanup()
	}

	src, err := s.fetchPostSource(ctx, job.Request.URL, cookieFile)
	if err != nil {
		s.fail(job, "post lookup failed: "+err.Error())
		return nil, "", false
	}
	if len(src.items) == 0 {
		s.fail(job, "post has no photos or videos")
		return nil, "", false
	}

	meta := &SourceMeta{Description: src.text, Tags: textHashtags(src.text)}
	// Title is the first text line; setting it lets hashtags() skip tags already shown there.
	meta.Title = DisplayTitle(meta)
	title := meta.Title
	s.reportStage(job, StageMetadata, title)
	if cbs := s.callbacksOf(job); cbs != nil && cbs.OnHashtags != nil {
		cbs.OnHashtags(AllHashtags(meta))
	}

	s.reportStage(job, StageDownload, "")
	limit := s.telegramFileLimitBytes(ctx)
	media = make([]PostMedia, 0, len(src.items))
	for i, it := range src.items {
		base := filepath.Join(dir, fmt.Sprintf("%s_%d", job.VideoID, i+1))
		var p string
		switch {
		case it.info != nil:
			p, err = s.downloadInfoJSON(ctx, it.info, base, cookieFile)
		case it.video:
			p = base + ".mp4"
			err = downloadHTTP(ctx, it.url, p)
		default:
			p = base + mediaExt(it.url)
			err = downloadHTTP(ctx, it.url, p)
		}
		if err != nil {
			s.fail(job, fmt.Sprintf("download failed (item %d/%d): %s", i+1, len(src.items), err))
			return nil, "", false
		}
		if it.video {
			// Same output contract as TikTok/Shorts: H.264/AAC mp4 within the size budget.
			s.setStatus(job, StatusProcessing)
			s.reportStage(job, StageReencode, "")
			if p, err = s.ReencodeWithSubs(ctx, p, "", false, 0, nil); err != nil {
				s.fail(job, "re-encode failed: "+err.Error())
				return nil, "", false
			}
			if err := checkFileSize(p, limit); err != nil {
				s.fail(job, err.Error())
				return nil, "", false
			}
		}
		media = append(media, PostMedia{Path: p, Video: it.video})
		s.reportProgress(job, ProgressUpdate{Stage: StageDownload, Percent: (i + 1) * 100 / len(src.items)})
	}

	m = newPostManifest(title, AllHashtags(meta), FormatCaption(title, CaptionHashtags(meta)), media)
	if isTweet {
		m.TweetText, m.Caption = src.text, formatPostCaption(src.text)
	}
	m.save(manifestPath)
	s.logger.Info("post ready", slog.String("job", job.ID), slog.Int("items", len(media)))
	return media, s.captionInRequestedLang(ctx, job, manifestPath, m), true
}

func (s *Service) lockPostFiles(videoID string) (unlock func()) {
	s.mu.Lock()
	files := s.postFileLocks[videoID]
	if files == nil {
		files = &sync.Mutex{}
		s.postFileLocks[videoID] = files
	}
	s.mu.Unlock()

	files.Lock()
	return files.Unlock
}

const captionTranslateTimeout = 30 * time.Second

var translatePost = translate.Post

func (s *Service) captionInRequestedLang(ctx context.Context, job *Job, manifestPath string, m *postManifest) string {
	lang := job.Request.CaptionLang
	if lang == "" || job.Request.NoDesc || m.TweetText == "" {
		return m.Caption
	}
	if text := m.TranslationsByLang[lang]; text != "" {
		return formatPostCaption(text)
	}

	s.reportStage(job, StageTranslate, lang)
	ctx, cancel := context.WithTimeout(ctx, captionTranslateTimeout)
	defer cancel()
	cfg := translate.ResolveConfig(ctx, s.cfg)
	text, err := translatePost(ctx, cfg, m.TweetText, lang)
	cbs := s.callbacksOf(job)
	if err != nil {
		s.logger.Warn("caption translation failed, keeping the original", slog.String("job", job.ID), slog.Any("error", err))
		if cbs != nil && cbs.OnTranslationFailed != nil {
			cbs.OnTranslationFailed()
		}
		return m.Caption
	}
	if cbs != nil && cbs.OnTranslation != nil {
		cbs.OnTranslation("gemini/" + cfg.Model)
	}
	if m.TranslationsByLang == nil {
		m.TranslationsByLang = map[string]string{}
	}
	m.TranslationsByLang[lang] = text
	m.save(manifestPath)
	return formatPostCaption(text)
}

// Telegram counts the limit after entity parsing: https://core.telegram.org/bots/api#sendvideo
const telegramCaptionLimitUTF16 = 1024

func formatPostCaption(text string) string {
	text = truncateUTF16WithEllipsis(strings.TrimSpace(text), telegramCaptionLimitUTF16)
	if text == "" {
		return ""
	}
	first, rest, multiline := strings.Cut(text, "\n")
	caption := "<b>" + html.EscapeString(first) + "</b>"
	if multiline {
		caption += "\n" + html.EscapeString(rest)
	}
	return caption
}

func truncateUTF16WithEllipsis(s string, limit int) string {
	units, cut := 0, 0
	for i, r := range s {
		units += utf16.RuneLen(r)
		if units > limit {
			return strings.TrimSpace(s[:cut]) + "…"
		}
		if units < limit {
			cut = i + len(string(r))
		}
	}
	return s
}

func (s *Service) finishPost(job *Job, media []PostMedia, caption string) {
	s.markDone(job, media[0].Path, caption)
	cbs := s.callbacksOf(job)
	s.reportStage(job, StageUpload, "")
	switch {
	case cbs == nil:
	case cbs.OnPostDone != nil:
		cbs.OnPostDone(media, caption)
	case cbs.OnDone != nil:
		cbs.OnDone(media[0].Path, caption)
	}
}

func readPostManifest(p string) (*postManifest, []PostMedia) {
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, nil
	}
	var m postManifest
	if json.Unmarshal(data, &m) != nil || len(m.Items) == 0 {
		return nil, nil
	}
	media := make([]PostMedia, 0, len(m.Items))
	for _, it := range m.Items {
		full := filepath.Join(filepath.Dir(p), it.Name)
		// Cleanup may have expired some files; refetch the whole post then.
		if st, err := os.Stat(full); err != nil || st.Size() == 0 {
			return nil, nil
		}
		media = append(media, PostMedia{Path: full, Video: it.Video})
	}
	return &m, media
}

func newPostManifest(title string, tags []string, caption string, media []PostMedia) *postManifest {
	m := &postManifest{Title: title, Tags: tags, Caption: caption}
	for _, it := range media {
		m.Items = append(m.Items, struct {
			Name  string `json:"name"`
			Video bool   `json:"video"`
		}{filepath.Base(it.Path), it.Video})
	}
	return m
}

func (m *postManifest) predatesTweetText() bool {
	return m.TweetText == "" && m.Caption != ""
}

func (m *postManifest) save(p string) {
	if data, err := json.Marshal(m); err == nil {
		_ = os.WriteFile(p, data, 0644)
	}
}

func cookieDomainFor(raw string) string {
	switch {
	case instagramShortcode(raw) != "":
		return "instagram.com"
	case tweetID(raw) != "":
		return "x.com"
	case IsTikTokURL(raw):
		return "tiktok.com"
	default:
		return "youtube.com"
	}
}

func (s *Service) fetchPostSource(ctx context.Context, rawURL, cookieFile string) (*postSource, error) {
	if id := tweetID(rawURL); id != "" {
		return s.fetchTweet(ctx, id, rawURL, cookieFile)
	}
	return s.fetchInstagramPost(ctx, rawURL, cookieFile)
}

// tweet is the part of X's GraphQL post object that the bot uses.
type tweet struct {
	RestID string `json:"rest_id"`
	Note   struct {
		Results struct {
			Result struct {
				Text string `json:"text"`
			} `json:"result"`
		} `json:"note_tweet_results"`
	} `json:"note_tweet"` // full text of posts longer than 280 characters
	Legacy *struct {
		FullText string `json:"full_text"`
		Entities struct {
			URLs []struct {
				URL         string `json:"url"`
				ExpandedURL string `json:"expanded_url"`
			} `json:"urls"`
		} `json:"entities"`
		ExtendedEntities struct {
			Media []tweetMedia `json:"media"`
		} `json:"extended_entities"`
	} `json:"legacy"`
}

type tweetMedia struct {
	URL           string `json:"url"`
	Type          string `json:"type"` // photo, video, animated_gif
	MediaURLHTTPS string `json:"media_url_https"`
	VideoInfo     struct {
		DurationMillis float64 `json:"duration_millis"`
		Variants       []struct {
			ContentType string  `json:"content_type"`
			Bitrate     float64 `json:"bitrate"`
			URL         string  `json:"url"`
		} `json:"variants"`
	} `json:"video_info"`
}

// fetchTweet reads the X API response that yt-dlp saves with --write-pages: its own output drops photos.
func (s *Service) fetchTweet(ctx context.Context, id, rawURL, cookieFile string) (*postSource, error) {
	bin, err := YTDLPBinary()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "gemfactory-tweet-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	// Without --use-extractors yt-dlp would also follow links found in the post.
	args := append(s.baseYTDLPArgs(ctx, cookieFile), "--ignore-no-formats-error", "--write-pages", "--use-extractors", "twitter", "-J", "--", rawURL)
	cmd := command(ctx, bin, args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	_, runErr := cmd.Output()

	// yt-dlp exits with an error for posts without video, yet the response is already saved.
	dumps, _ := filepath.Glob(filepath.Join(dir, "*.dump"))
	for _, p := range dumps {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if tw := findTweet(data, id); tw != nil {
			return tw.source(float64(s.telegramFileLimitBytes(ctx))), nil
		}
	}
	if runErr != nil {
		return nil, fmt.Errorf("yt-dlp: %w: %s", runErr, truncate(stderr.String(), 2000))
	}
	return nil, fmt.Errorf("no data from X: the post is deleted or hidden")
}

// findTweet returns the post with the given ID from anywhere in an X API response, or nil.
func findTweet(raw json.RawMessage, id string) *tweet {
	var tw tweet
	if json.Unmarshal(raw, &tw) == nil && tw.RestID == id && tw.Legacy != nil {
		return &tw
	}
	var children []json.RawMessage
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) == nil {
		children = slices.Collect(maps.Values(object))
	} else if json.Unmarshal(raw, &children) != nil {
		return nil
	}
	for _, child := range children {
		if found := findTweet(child, id); found != nil {
			return found
		}
	}
	return nil
}

func (tw *tweet) source(limitBytes float64) *postSource {
	media := tw.Legacy.ExtendedEntities.Media
	text := tw.Legacy.FullText
	if note := tw.Note.Results.Result.Text; note != "" {
		text = note
	}
	for _, m := range media {
		text = strings.ReplaceAll(text, m.URL, "")
	}
	for _, u := range tw.Legacy.Entities.URLs {
		text = strings.ReplaceAll(text, u.URL, u.ExpandedURL)
	}
	src := &postSource{text: strings.TrimSpace(html.UnescapeString(text))}

	for _, m := range media {
		if m.Type == "photo" {
			src.items = append(src.items, postItem{url: m.MediaURLHTTPS + "?name=orig"})
			continue
		}
		dur := m.VideoInfo.DurationMillis / 1000
		// Best mp4 whose estimated size fits the Telegram budget; the smallest one otherwise (re-encode caps it).
		var best, smallest string
		var bestRate, smallRate float64
		for _, v := range m.VideoInfo.Variants {
			if v.ContentType != "video/mp4" {
				continue
			}
			if smallest == "" || v.Bitrate < smallRate {
				smallest, smallRate = v.URL, v.Bitrate
			}
			if v.Bitrate/8*dur <= limitBytes && (best == "" || v.Bitrate > bestRate) {
				best, bestRate = v.URL, v.Bitrate
			}
		}
		if best == "" {
			best = smallest
		}
		if best != "" {
			src.items = append(src.items, postItem{video: true, url: best})
		}
	}
	return src
}

// igInfo is the subset of yt-dlp's -J output used for posts; a carousel is a playlist of entries.
type igInfo struct {
	Type        string            `json:"_type"`
	Description string            `json:"description"`
	Entries     []json.RawMessage `json:"entries"`
}

type igEntry struct {
	Formats    []json.RawMessage `json:"formats"`
	Thumbnails []struct {
		URL string `json:"url"`
	} `json:"thumbnails"`
}

// fetchInstagramPost lists post media via yt-dlp, which handles IG's anonymous API; photo entries
// carry no formats, so their full-size image is the best (last) thumbnail.
func (s *Service) fetchInstagramPost(ctx context.Context, rawURL, cookieFile string) (*postSource, error) {
	bin, err := YTDLPBinary()
	if err != nil {
		return nil, err
	}
	args := append(s.baseYTDLPArgs(ctx, cookieFile), "--ignore-no-formats-error", "-J", "--", rawURL)
	cmd := command(ctx, bin, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("yt-dlp: %w: %s", err, truncate(stderr.String(), 2000))
	}

	var info igInfo
	if err := json.Unmarshal(out, &info); err != nil {
		return nil, fmt.Errorf("parse yt-dlp output: %w", err)
	}
	entries := info.Entries
	if info.Type != "playlist" {
		entries = []json.RawMessage{out}
	}

	src := &postSource{text: info.Description}
	for _, raw := range entries {
		var e igEntry
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		switch {
		case len(e.Formats) > 0:
			src.items = append(src.items, postItem{video: true, info: raw})
		case len(e.Thumbnails) > 0:
			src.items = append(src.items, postItem{url: e.Thumbnails[len(e.Thumbnails)-1].URL})
		}
	}
	return src, nil
}

// downloadInfoJSON downloads a video from an already extracted info dict, skipping a second IG API round trip.
func (s *Service) downloadInfoJSON(ctx context.Context, info json.RawMessage, base, cookieFile string) (string, error) {
	bin, err := YTDLPBinary()
	if err != nil {
		return "", err
	}
	infoPath := base + ".info.json"
	if err := os.WriteFile(infoPath, info, 0644); err != nil {
		return "", err
	}
	args := append(s.baseYTDLPArgs(ctx, cookieFile),
		"-f", formatSelector("", false, true, false, false),
		"--merge-output-format", "mp4",
		"--load-info-json", infoPath,
		"-o", base+".%(ext)s",
	)
	if out, err := command(ctx, bin, args...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("yt-dlp: %w: %s", err, truncate(string(out), 2000))
	}
	return base + ".mp4", nil
}

// httpClient is shared by every downloader HTTP call; the 3-minute cap bounds media downloads,
// shorter API calls set their own deadline on the context.
var httpClient = &http.Client{Timeout: 3 * time.Minute}

// fetch GETs rawURL with a browser User-Agent and fails on non-200 responses; the caller closes the body.
func fetch(ctx context.Context, rawURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0 Safari/537.36")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

func downloadHTTP(ctx context.Context, rawURL, outPath string) error {
	resp, err := fetch(ctx, rawURL)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	tmp := outPath + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, outPath)
}

// mediaExt returns the image extension from a CDN URL path, defaulting to .jpg.
func mediaExt(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil {
		switch ext := strings.ToLower(path.Ext(u.Path)); ext {
		case ".jpg", ".jpeg", ".png", ".webp":
			return ext
		}
	}
	return ".jpg"
}

var hashtagRe = regexp.MustCompile(`#([\p{L}\p{N}_]+)`)

// textHashtags pulls unique #tags (without '#') from post text.
func textHashtags(text string) []string {
	var tags []string
	seen := map[string]bool{}
	for _, m := range hashtagRe.FindAllStringSubmatch(text, -1) {
		if k := strings.ToLower(m[1]); !seen[k] {
			seen[k] = true
			tags = append(tags, m[1])
		}
	}
	return tags
}
