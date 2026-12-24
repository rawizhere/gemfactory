package downloader

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gemfactory/internal/format"
	"gemfactory/internal/media"
	"gemfactory/internal/settings"
)

var errIncompleteStream = errors.New("incomplete stream: video duration is shorter than expected")

// ytdlp is the only code that starts yt-dlp: it owns the flags, retries, CDN fallback and error reading.
type ytdlp struct {
	cfg    *settings.Provider
	logger *slog.Logger
	run    runner
	wait   func(ctx context.Context, d time.Duration) error // pause between retries
}

// ytdlpRun describes one yt-dlp process.
type ytdlpRun struct {
	args   []string
	dir    string
	onLine func(line string) bool // sees each output line; true marks progress, which stays out of stderr
}

// runner starts yt-dlp and waits for it. A failed run returns a *ytdlpError.
type runner func(ctx context.Context, r ytdlpRun) (stdout []byte, stderr string, err error)

func newYTDLP(cfg *settings.Provider, logger *slog.Logger) *ytdlp {
	return &ytdlp{cfg: cfg, logger: logger, run: execYTDLP, wait: sleep}
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// maxStderr caps the captured error output of one run.
const maxStderr = 64 << 10

func execYTDLP(ctx context.Context, r ytdlpRun) ([]byte, string, error) {
	bin, err := exec.LookPath("yt-dlp")
	if err != nil {
		return nil, "", fmt.Errorf("yt-dlp not found in PATH: %w", err)
	}
	cmd := command(ctx, bin, r.args...)
	cmd.Dir = r.dir

	var stdout bytes.Buffer
	var stderr strings.Builder
	errLines := &lineWriter{line: func(line string) {
		if (r.onLine == nil || !r.onLine(line)) && stderr.Len() < maxStderr {
			stderr.WriteString(line + "\n")
		}
	}}
	cmd.Stdout, cmd.Stderr = &stdout, errLines
	outLines := &lineWriter{line: func(line string) { r.onLine(line) }}
	if r.onLine != nil {
		cmd.Stdout = outLines
	}
	err = cmd.Run()
	errLines.flush()
	outLines.flush()
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	if err != nil {
		return nil, stderr.String(), newYTDLPError(err, stderr.String())
	}
	return stdout.Bytes(), stderr.String(), nil
}

// lineWriter passes each non-empty line to line; yt-dlp and ffmpeg end progress lines with \r.
type lineWriter struct {
	buf  []byte
	line func(string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexAny(w.buf, "\r\n")
		if i < 0 {
			return len(p), nil
		}
		w.emit(w.buf[:i])
		w.buf = w.buf[i+1:]
	}
}

func (w *lineWriter) flush() {
	w.emit(w.buf)
	w.buf = nil
}

func (w *lineWriter) emit(b []byte) {
	if s := strings.TrimSpace(string(b)); s != "" {
		w.line(s)
	}
}

// EnsureYTDLP reports whether yt-dlp is in PATH (installed by the image).
func EnsureYTDLP() error {
	if _, err := exec.LookPath("yt-dlp"); err != nil {
		return fmt.Errorf("yt-dlp not found in PATH: %w", err)
	}
	return nil
}

func StartYTDLPUpdateLoop(ctx context.Context) {
	go func() {
		updateToNightly(ctx)
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				updateToNightly(ctx)
			}
		}
	}()
}

func updateToNightly(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	_, _, _ = execYTDLP(ctx, ytdlpRun{args: []string{"--update-to", "nightly"}})
}

// writeInfo saves the video's info dict as <base>.info.json.
func (y *ytdlp) writeInfo(ctx context.Context, url, base, cookie string) error {
	args := append(y.baseArgs(ctx, cookie), "--write-info-json", "--skip-download", "-o", base, "--", url)
	_, _, err := y.run(ctx, ytdlpRun{args: args})
	return err
}

// infoJSON returns the info dict of url.
func (y *ytdlp) infoJSON(ctx context.Context, url, cookie string, extra ...string) ([]byte, error) {
	args := append(append(y.baseArgs(ctx, cookie), extra...), "-J", "--", url)
	out, _, err := y.run(ctx, ytdlpRun{args: args})
	return out, err
}

// savePages saves X's API responses for url as .dump files in dir.
func (y *ytdlp) savePages(ctx context.Context, url, dir, cookie string) error {
	// Without --use-extractors yt-dlp would also follow links found in the post.
	args := append(y.baseArgs(ctx, cookie), "--ignore-no-formats-error", "--write-pages", "--use-extractors", "twitter", "-J", "--", url)
	_, _, err := y.run(ctx, ytdlpRun{args: args, dir: dir})
	return err
}

// downloadPostVideo downloads an already extracted info dict to <base>.mp4, which saves a second Instagram API call.
func (y *ytdlp) downloadPostVideo(ctx context.Context, info json.RawMessage, base, cookie string) (string, error) {
	infoPath := base + ".info.json"
	if err := os.WriteFile(infoPath, info, 0644); err != nil {
		return "", err
	}
	args := append(y.baseArgs(ctx, cookie),
		"-f", formatSelector("", false, true, false, false),
		"--merge-output-format", "mp4",
		"--load-info-json", infoPath,
		"-o", base+".%(ext)s",
	)
	if _, _, err := y.run(ctx, ytdlpRun{args: args}); err != nil {
		return "", err
	}
	return base + ".mp4", nil
}

// subtitleDownloadAttempts is how many times a failing subtitle download is tried before giving up.
const subtitleDownloadAttempts = 3

// subtitles saves the lang track as <base>.<lang>.vtt.
func (y *ytdlp) subtitles(ctx context.Context, url, lang, base, cookie string) error {
	args := append(y.baseArgs(ctx, cookie),
		"--write-sub",
		"--sub-lang", lang,
		"--sub-format", "vtt",
		"--skip-download",
		"-o", base,
		"--", url,
	)
	for attempt := 1; ; attempt++ {
		_, _, err := y.run(ctx, ytdlpRun{args: args})
		if err == nil {
			return nil
		}
		y.logger.Warn("subtitle download attempt failed",
			slog.String("url", url), slog.String("lang", lang),
			slog.Int("attempt", attempt), slog.Int("of", subtitleDownloadAttempts),
			slog.String("error", truncate(err.Error(), 500)))
		if attempt == subtitleDownloadAttempts {
			return fmt.Errorf("yt-dlp subtitle download failed: %w", err)
		}
		if err := y.wait(ctx, time.Duration(attempt)*15*time.Second); err != nil {
			return err
		}
	}
}

// dlOpts describes one yt-dlp download; endMs > startMs cuts that section via --download-sections.
type dlOpts struct {
	req            ClipRequest
	out, cookie    string
	startMs, endMs float64
	vertical       bool
	infoPath       string // info.json saved by writeInfo; the CDN choice reads it instead of asking YouTube again
	onProgress     func(ProgressUpdate)

	fallback bool   // fetch with other YouTube clients after an incomplete stream
	loadInfo string // download from this info.json instead of the URL
}

func (o dlOpts) sectionMs() float64 { return max(o.endMs-o.startMs, 0) }

// download fetches the media into o.out. A stream shorter than asked for is fetched once more through other YouTube clients.
func (y *ytdlp) download(ctx context.Context, o dlOpts) error {
	err := y.downloadViaCDN(ctx, o)
	if errors.Is(err, errIncompleteStream) {
		y.logger.Warn("incomplete stream detected, retrying with fallback fetch strategy", slog.String("url", o.req.URL), slog.Any("error", err))
		_ = os.Remove(o.out)
		o.fallback, o.infoPath = true, ""
		err = y.downloadViaCDN(ctx, o)
	}
	return err
}

// downloadViaCDN runs the download according to YTDLP_CDN_STRATEGY.
func (y *ytdlp) downloadViaCDN(ctx context.Context, o dlOpts) error {
	strategy := y.cfg.Value(ctx, settings.YTDLPCDNStrategy)
	if strategy == "fallback_first" && IsYouTubeURL(o.req.URL) {
		return y.downloadFallbackFirst(ctx, o)
	}

	err := y.downloadOnce(ctx, o)
	if err == nil {
		return nil
	}
	if strategy == "primary_first" && isGooglevideoNetworkError(err) {
		return y.downloadWithFallbackCDN(ctx, o, err)
	}
	y.logger.Warn("download failed, retrying once", slog.String("url", o.req.URL), slog.Any("error", err))
	if err := y.wait(ctx, 10*time.Second); err != nil {
		return err
	}
	return y.downloadOnce(ctx, o)
}

func (y *ytdlp) downloadOnce(ctx context.Context, o dlOpts) error {
	if err := os.MkdirAll(filepath.Dir(o.out), 0755); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}

	expectedMs := o.sectionMs()
	format := formatSelector(o.req.Quality, o.req.HQ, o.req.Shorts, o.req.AudioOnly, o.vertical)
	args := append(y.baseArgs(ctx, o.cookie), "-f", format, "--newline")
	if o.fallback {
		args = append(args, fallbackFetchArgs()...)
	}
	if !o.req.AudioOnly {
		args = append(args, "--merge-output-format", "mp4")
	}
	if expectedMs > 0 {
		section := fmt.Sprintf("*%s-%s", FormatTimecode(o.startMs), FormatTimecode(o.endMs))
		args = append(args, "--download-sections", section, "--force-keyframes-at-cuts")
	}
	baseOut := strings.TrimSuffix(o.out, filepath.Ext(o.out))
	args = append(args, "-o", baseOut+".%(ext)s")
	if o.loadInfo != "" {
		args = append(args, "--load-info-json", o.loadInfo)
	} else {
		args = append(args, "--", o.req.URL)
	}

	y.logger.Info("yt-dlp download starting",
		slog.String("url", o.req.URL),
		slog.Bool("sections", expectedMs > 0),
		slog.String("format", format))
	_, stderr, err := y.run(ctx, ytdlpRun{args: args, onLine: func(line string) bool {
		upd, ok := parseYTDLPProgress(line)
		if !ok {
			upd, ok = parseSectionProgress(line, expectedMs)
		}
		if ok && o.onProgress != nil {
			o.onProgress(upd)
		}
		return ok
	}})
	if err != nil {
		return err
	}

	// yt-dlp picks the container, so the file may have another extension than o.out.
	if _, err := os.Stat(o.out); err != nil {
		for _, ext := range []string{".mp4", ".mkv", ".webm", ".m4a", ".opus", ".mp3"} {
			alt := baseOut + ext
			if _, err := os.Stat(alt); err == nil {
				if err := os.Rename(alt, o.out); err != nil {
					return fmt.Errorf("rename %s to %s: %w", alt, o.out, err)
				}
				break
			}
		}
		if _, err := os.Stat(o.out); err != nil {
			return newYTDLPError(fmt.Errorf("segment output not found at %s", o.out), stderr)
		}
	}

	if expectedMs > 0 && !o.req.AudioOnly {
		if info, err := media.Probe(o.out); err == nil && info.VideoDuration > 0 {
			videoDur, audioDur, expectedSec := info.VideoDuration, info.AudioDuration, expectedMs/1000
			if expectedSec-videoDur > 2.0 || (expectedSec > 5.0 && audioDur > 0 && math.Abs(videoDur-audioDur) > 2.0) {
				_ = os.Remove(o.out)
				return fmt.Errorf("%w (video: %.2fs, audio: %.2fs, expected: %.2fs)", errIncompleteStream, videoDur, audioDur, expectedSec)
			}
		}
	}
	return nil
}

// baseArgs returns the common flags for every yt-dlp invocation.
func (y *ytdlp) baseArgs(ctx context.Context, cookieFile string) []string {
	socketTimeout := y.cfg.Int(ctx, settings.YTDLPSocketTimeout)
	args := []string{
		"--ignore-config",
		"--no-playlist",
		"--no-playlist-reverse",
		"--js-runtimes", "node",
		"--remote-components", "ejs:github",
		"-N", "4",
		"--add-header", "Accept-Language:en-US,en;q=0.9",
		"--extractor-args", "youtube:lang=en",
		// mweb keeps DASH alive now that web is SABR'd; web_safari adds an HLS fallback.
		"--extractor-args", "youtube:player_client=default,mweb,web_safari",
		"--progress-template", "download:[download] %(progress._percent_str)s of %(progress._total_bytes_estimate_str|progress._total_bytes_str)s at %(progress._speed_str)s ETA %(progress._eta_str)s",
		"--extractor-retries", "3",
		"--socket-timeout", strconv.Itoa(socketTimeout),
		// Section downloads run in ffmpeg, which ignores --socket-timeout; rw_timeout is in microseconds.
		"--downloader-args", fmt.Sprintf("ffmpeg_i:-rw_timeout %d", socketTimeout*1_000_000),
		"--retries", strconv.Itoa(y.cfg.Int(ctx, settings.YTDLPRetries)),
		"--fragment-retries", "3",
	}
	if cookieFile != "" {
		args = append(args, "--cookies", cookieFile)
	}
	if proxy := y.cfg.Value(ctx, settings.YTDLPProxy); proxy != "" {
		args = append(args, "--proxy", proxy)
	}
	if potURL := os.Getenv("BGUTIL_POT_URL"); potURL != "" {
		args = append(args, "--extractor-args", "youtubepot-bgutilhttp:base_url="+potURL)
	}
	return args
}

// fallbackFetchArgs overrides player_client (web_safari+android instead of mweb) and disables concurrent fragments; appended after base args so they win.
func fallbackFetchArgs() []string {
	return []string{
		"--extractor-args", "youtube:player_client=web_safari,android",
		"-N", "1",
	}
}

var ytDlpProgressRe = regexp.MustCompile(`\[download\]\s+(\d+(?:\.\d+)?)%(?:\s+of\s+~?\s*([^\s]+))?(?:\s+at\s+([^\s]+))?(?:\s+ETA\s+([^\s]+))?`)
var ffmpegSectionTimeRe = regexp.MustCompile(`time=(\d{2}:\d{2}:\d{2}(?:\.\d+)?)`)
var ffmpegSectionSizeRe = regexp.MustCompile(`size=\s*([^\s]+)`)
var ffmpegSectionSpeedRe = regexp.MustCompile(`speed=\s*([^\s]+)`)
var ffmpegSectionBitrateRe = regexp.MustCompile(`bitrate=\s*([^\s]+)`)

// FormatHumanSize renders a yt-dlp/ffmpeg size (binary units, e.g. "25.40MiB") in human form.
func FormatHumanSize(raw string) string {
	raw = strings.TrimSpace(raw)
	lower := strings.ToLower(raw)
	num := strings.TrimRight(lower, "kmgib")
	unit := lower[len(num):]
	v, err := strconv.ParseFloat(strings.TrimSpace(num), 64)
	if err != nil || unit == "" {
		return raw
	}
	bytes := v * 1024
	switch unit[0] {
	case 'm':
		bytes *= 1024
	case 'g':
		bytes *= 1024 * 1024
	}
	return format.Bytes(int64(bytes))
}

// formatSelector picks the yt-dlp -f expression for the given quality tier.
// Vertical videos are capped by width so their full height fits the tier.
func formatSelector(quality string, hq, shorts, audioOnly, vertical bool) string {
	if audioOnly {
		return "bestaudio/best"
	}
	dim := "height"
	if vertical {
		dim = "width"
	}
	switch {
	case shorts && hq:
		// No caps: best stream of any codec; the re-encode step fits it into the Telegram size limit.
		return "bestvideo+bestaudio/best"
	case shorts:
		return "bestvideo[vcodec^=avc1]+bestaudio[acodec^=mp4a]/bestvideo[ext=mp4]+bestaudio[ext=m4a]/bestvideo+bestaudio/best"
	case hq:
		return fmt.Sprintf("bestvideo[%s<=1440]+bestaudio/best[%s<=1440]", dim, dim)
	case quality == "720p" || quality == "720":
		return fmt.Sprintf("bestvideo[%s<=720]+bestaudio/best[%s<=720]", dim, dim)
	default:
		maxHeight := 1080
		if q, err := strconv.Atoi(strings.TrimSuffix(quality, "p")); err == nil && q > 0 {
			maxHeight = q
		}
		return fmt.Sprintf("bestvideo[%s<=%d]+bestaudio/best[%s<=%d]", dim, maxHeight, dim, maxHeight)
	}
}

// parseYTDLPProgress parses a "[download] 42.0% of 25.40MiB at 4.12MiB/s ETA 00:03" line.
func parseYTDLPProgress(line string) (ProgressUpdate, bool) {
	m := ytDlpProgressRe.FindStringSubmatch(line)
	if m == nil {
		return ProgressUpdate{}, false
	}
	pct, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return ProgressUpdate{}, false
	}
	upd := ProgressUpdate{Percent: int(pct)}
	if m[2] != "" {
		upd.Size = FormatHumanSize(m[2])
	}
	if !strings.EqualFold(m[3], "unknown") {
		upd.Speed = m[3]
	}
	if !strings.EqualFold(m[4], "unknown") {
		upd.ETA = m[4]
	}
	return upd, true
}

// parseSectionProgress parses ffmpeg's "size=... time=... bitrate=... speed=..." status line of a
// --download-sections fetch; speed is shown as throughput (bitrate x speed) when both are known.
func parseSectionProgress(line string, expectedMs float64) (ProgressUpdate, bool) {
	tm := ffmpegSectionTimeRe.FindStringSubmatch(line)
	if tm == nil || expectedMs <= 0 {
		return ProgressUpdate{}, false
	}
	curMs, err := ParseTimecode(tm[1])
	if err != nil {
		return ProgressUpdate{}, false
	}
	upd := ProgressUpdate{Percent: min(int(curMs/expectedMs*100), 100)}
	if m := ffmpegSectionSizeRe.FindStringSubmatch(line); m != nil {
		upd.Size = FormatHumanSize(m[1])
	}
	if m := ffmpegSectionSpeedRe.FindStringSubmatch(line); m != nil {
		upd.Speed = m[1]
		mult, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(m[1], "x")), 64)
		if br := ffmpegSectionBitrateRe.FindStringSubmatch(line); br != nil && err == nil && mult > 0 {
			raw := strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(br[1]), "kbits/s"), "kbps")
			if kbps, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil {
				upd.Speed = format.Bytes(int64(kbps*mult/8*1024)) + "/s"
			}
		}
	}
	return upd, true
}
