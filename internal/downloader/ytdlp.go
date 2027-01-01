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

type ytdlp struct {
	cfg    *settings.Provider
	logger *slog.Logger
	run    runner
	wait   func(ctx context.Context, d time.Duration) error
}

type ytdlpRun struct {
	args   []string
	dir    string
	onLine func(line string) (isProgress bool)
}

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

const maxStderr = 64 << 10

func execYTDLP(ctx context.Context, r ytdlpRun) ([]byte, string, error) {
	bin, err := exec.LookPath("yt-dlp")
	if err != nil {
		return nil, "", fmt.Errorf("yt-dlp not found in PATH: %w", err)
	}
	cmd := command(ctx, bin, r.args...)
	cmd.Dir = r.dir

	var stdout bytes.Buffer
	var stderr tailBuffer
	errLines := &lineWriter{line: func(line string) {
		if r.onLine == nil || !r.onLine(line) {
			_, _ = stderr.Write([]byte(line + "\n"))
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
	buf  tailBuffer
	line func(string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexAny(p, "\r\n")
		if i < 0 {
			_, _ = w.buf.Write(p)
			break
		}
		_, _ = w.buf.Write(p[:i])
		w.flush()
		p = p[i+1:]
	}
	return n, nil
}

func (w *lineWriter) flush() {
	if s := strings.TrimSpace(w.buf.String()); s != "" {
		w.line(s)
	}
	w.buf = w.buf[:0]
}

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
	if _, _, err := execYTDLP(ctx, ytdlpRun{args: []string{"--update-to", "nightly"}}); err != nil && parent.Err() == nil {
		slog.Warn("yt-dlp nightly update failed", "error", err)
	}
}

func (y *ytdlp) runURL(ctx context.Context, r ytdlpRun, url string) ([]byte, string, error) {
	src, err := ParseMediaURL(url)
	if err != nil {
		return nil, "", err
	}
	r.args = append(r.args, "--", src.CanonicalURL)
	return y.run(ctx, r)
}

func (y *ytdlp) writeInfo(ctx context.Context, url, base, cookie string) error {
	args := append(y.baseArgs(ctx, cookie), "--write-info-json", "--skip-download", "-o", base)
	_, _, err := y.runURL(ctx, ytdlpRun{args: args}, url)
	return err
}

func (y *ytdlp) infoJSON(ctx context.Context, url, cookie string, extra ...string) ([]byte, error) {
	args := append(append(y.baseArgs(ctx, cookie), extra...), "-J")
	out, _, err := y.runURL(ctx, ytdlpRun{args: args}, url)
	return out, err
}

func (y *ytdlp) savePages(ctx context.Context, url, dir, cookie string) error {
	// Without --use-extractors yt-dlp would also follow links found in the post.
	args := append(y.baseArgs(ctx, cookie), "--ignore-no-formats-error", "--write-pages", "--use-extractors", "twitter", "-J")
	_, _, err := y.runURL(ctx, ytdlpRun{args: args, dir: dir}, url)
	return err
}

func (y *ytdlp) downloadPostVideo(ctx context.Context, info json.RawMessage, base, cookie string) (string, error) {
	infoPath := base + ".info.json"
	if err := writeFileAtomic(infoPath, info, 0644); err != nil {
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

const subtitleDownloadAttempts = 2

func (y *ytdlp) subtitles(ctx context.Context, url, lang, base, cookie string) error {
	args := append(y.baseArgs(ctx, cookie),
		"--write-sub",
		"--sub-lang", lang,
		"--sub-format", "vtt",
		"--skip-download",
		"-o", base,
	)
	_, _, err := y.runURL(ctx, ytdlpRun{args: args}, url)
	return err
}

type dlOpts struct {
	info           []byte
	probe          **media.Info
	req            ClipRequest
	out, cookie    string
	startMs, endMs float64
	vertical       bool
	onProgress     func(ProgressUpdate)

	otherClients bool
	loadInfo     string
}

func (o dlOpts) sectionMs() float64 { return max(o.endMs-o.startMs, 0) }

func (y *ytdlp) download(ctx context.Context, o dlOpts) error {
	src, err := ParseMediaURL(o.req.URL)
	if err != nil {
		return err
	}
	o.req.URL = src.CanonicalURL
	err = y.downloadViaCDN(ctx, o)
	if errors.Is(err, errIncompleteStream) {
		y.logger.Warn("incomplete stream detected, retrying with fallback fetch strategy", slog.String("url", o.req.URL), slog.Any("error", err))
		_ = os.Remove(o.out)
		o.otherClients, o.info = true, nil
		err = y.downloadViaCDN(ctx, o)
	}
	return err
}

func (y *ytdlp) downloadViaCDN(ctx context.Context, o dlOpts) error {
	strategy := y.cfg.Value(ctx, settings.YTDLPCDNStrategy)
	if strategy == "fallback_first" && IsYouTubeURL(o.req.URL) {
		return y.downloadFallbackFirst(ctx, o)
	}

	err := y.downloadOnce(ctx, o)
	if err == nil {
		return nil
	}
	if permanent(err) || errors.Is(err, errIncompleteStream) || ctx.Err() != nil {
		return err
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
	var formatArgs []string
	if IsTikTokURL(o.req.URL) && !o.req.AudioOnly {
		format, formatArgs = tiktokFormat(o.req, expectedMs > 0)
	}
	args := append(y.baseArgs(ctx, o.cookie), "-f", format, "--newline")
	args = append(args, formatArgs...)
	if o.otherClients {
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
	run := y.run
	if o.loadInfo != "" {
		args = append(args, "--load-info-json", o.loadInfo)
	} else {
		run = func(ctx context.Context, r ytdlpRun) ([]byte, string, error) { return y.runURL(ctx, r, o.req.URL) }
	}

	y.logger.Info("yt-dlp download starting",
		slog.String("url", o.req.URL),
		slog.Bool("sections", expectedMs > 0),
		slog.String("format", format))
	_, stderr, err := run(ctx, ytdlpRun{args: args, onLine: func(line string) bool {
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
		if info, err := media.ProbeContext(ctx, o.out); err == nil && info.VideoDuration > 0 {
			if o.probe != nil {
				*o.probe = info
			}
			videoDur, audioDur, expectedSec := info.VideoDuration, info.AudioDuration, expectedMs/1000
			if expectedSec-videoDur > 2.0 || (expectedSec > 5.0 && audioDur > 0 && math.Abs(videoDur-audioDur) > 2.0) {
				_ = os.Remove(o.out)
				return fmt.Errorf("%w (video: %.2fs, audio: %.2fs, expected: %.2fs)", errIncompleteStream, videoDur, audioDur, expectedSec)
			}
		}
	}
	return nil
}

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
	if bin := os.Getenv("FFMPEG_BINARY"); bin != "" {
		args = append(args, "--ffmpeg-location", bin)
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
		return "bestvideo+bestaudio/best"
	case shorts:
		return "bestvideo[vcodec^=avc1]+bestaudio[acodec^=mp4a]/bestvideo[ext=mp4]+bestaudio[ext=m4a]/bestvideo+bestaudio/best"
	case hq:
		return fmt.Sprintf("bestvideo[%s<=1440]+bestaudio/best[%s<=1440]", dim, dim)
	default:
		maxHeight := 1080
		if q, ok := resolutionLimit(quality); ok {
			maxHeight = q
		}
		return fmt.Sprintf("bestvideo[%s<=%d]+bestaudio/best[%s<=%d]", dim, maxHeight, dim, maxHeight)
	}
}

func resolutionLimit(quality string) (lines int, ok bool) {
	lines, err := strconv.Atoi(strings.TrimSuffix(quality, "p"))
	return lines, err == nil && lines > 0
}

func (r ClipRequest) capsBelowFullHD() bool {
	q, ok := resolutionLimit(r.Quality)
	return ok && !r.HQ && q < 1080
}

// tiktokFormat picks the highest resolution, and H.264 among equals: TikTok encodes both codecs to the same quality, and H.264 needs no re-encode.
func tiktokFormat(req ClipRequest, cut bool) (format string, args []string) {
	res := "res"
	if q, ok := resolutionLimit(req.Quality); ok && !req.HQ {
		res = fmt.Sprintf("res:%d", q)
	}
	args = []string{"-S", res + ",vcodec:h264"}
	if cut {
		// For a cut of two merged formats yt-dlp keeps only the first stream of each, which loses the sound.
		return "b/bv*+ba/bv*", args
	}
	// TikTok's audio-only format is the music track, not the sound of the video, so b comes before ba.
	return "bv*+b/bv*+ba/bv*/b", append(args, "--video-multistreams")
}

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
