package downloader

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gemfactory/internal/media"
)

// variantSuffix builds "-mp3", "-hq", "-720p", "-gif", "-ru" etc. so variants of one interval never collide.
func variantSuffix(req ClipRequest) string {
	var parts []string
	if req.AudioOnly {
		parts = append(parts, "mp3")
	}
	if req.HQ {
		parts = append(parts, "hq")
	} else if req.Quality != "" && req.Quality != "1080p" && req.Quality != "1080" {
		parts = append(parts, sanitizeName(req.Quality))
	}
	if req.GIF {
		parts = append(parts, "gif")
	}
	if req.SubsLang != "" {
		parts = append(parts, sanitizeName(req.SubsLang))
	}
	if req.SubsNoLLM {
		parts = append(parts, "yt")
	}
	if req.CaptionLang != "" {
		parts = append(parts, "caption", sanitizeName(req.CaptionLang))
	}
	if len(parts) == 0 {
		return ""
	}
	return "-" + strings.Join(parts, "-")
}

// fileNameWithTimecodeVariant builds "<id>_<start>_<end>" clip file names with an optional variant suffix.
func fileNameWithTimecodeVariant(videoID string, startMs, endMs float64, variant string) string {
	start := FormatTimecode(startMs)
	end := FormatTimecode(endMs)
	return fmt.Sprintf("%s_%s-%s%s", videoID, sanitizeName(start), sanitizeName(end), variant)
}

func sanitizeName(s string) string {
	return strings.NewReplacer(":", "", ".", "-", " ", "", "/", "-", "\\", "-").Replace(s)
}

// subtitleStyle burns subs in Lato with a translucent outline box; needs libass + Lato on the host.
const subtitleStyle = "Fontname=Lato\\,OutlineColour=&H40000000\\,BorderStyle=3"

func calculateBitrateCapKbps(durationSec float64, audioBitrateStr string, maxFileMB int, gif bool) float64 {
	if durationSec <= 0 || maxFileMB <= 0 {
		return 0
	}
	// Target slightly below limit to leave room for container/metadata overhead.
	targetMB := float64(maxFileMB) - 1.0
	if targetMB <= 0 {
		targetMB = float64(maxFileMB) * 0.95
	}
	totalBits := targetMB * 1024 * 1024 * 8
	audioKbps := 192.0
	if gif {
		audioKbps = 0.0
	} else if strings.HasSuffix(audioBitrateStr, "k") {
		if val, err := strconv.ParseFloat(strings.TrimSuffix(audioBitrateStr, "k"), 64); err == nil && val > 0 {
			audioKbps = val
		}
	}
	return max((totalBits/durationSec/1000.0)-audioKbps, 500)
}

var ffmpegOutTimeRe = regexp.MustCompile(`^out_time_(?:us|ms)=(\d+)`)
var ffmpegSpeedRe = regexp.MustCompile(`^speed=\s*([^\s]+)`)

func runFFmpeg(ctx context.Context, args []string, expectedMs float64, onProgress func(ProgressUpdate)) error {
	bin := os.Getenv("FFMPEG_BINARY")
	if bin == "" {
		var err error
		if bin, err = exec.LookPath("ffmpeg"); err != nil {
			return fmt.Errorf("ffmpeg not found in PATH")
		}
	}
	track := onProgress != nil && expectedMs > 0
	if track {
		args = append([]string{"-progress", "pipe:1", "-nostats"}, args...)
	}
	cmd := command(ctx, bin, append([]string{"-hide_banner"}, args...)...)
	var stderr tailBuffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start ffmpeg: %w", err)
	}
	var speed string
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		if !track {
			continue
		}
		line := scanner.Text()
		if m := ffmpegSpeedRe.FindStringSubmatch(line); m != nil {
			speed = strings.TrimSpace(m[1])
		}
		if m := ffmpegOutTimeRe.FindStringSubmatch(line); m != nil {
			if us, err := strconv.ParseInt(m[1], 10, 64); err == nil {
				pct := min(int(float64(us)/(expectedMs*1000)*100), 100)
				onProgress(ProgressUpdate{Percent: pct, Speed: speed})
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("ffmpeg failed: %w: %s", err, string(stderr[max(0, len(stderr)-2000):]))
	}
	return nil
}

// ReencodeWithSubs makes a Telegram-ready mp4 within the size budget; info is an earlier probe of clipPath or nil.
func (s *Service) ReencodeWithSubs(ctx context.Context, clipPath, trimmedVTT string, gif bool, expectedDurationMS float64, onProgress func(ProgressUpdate), info *media.Info) (string, error) {
	opts := s.GetEncodeOptions(ctx, trimmedVTT != "")
	maxSizeBytes := int64(opts.MaxFileMB) << 20
	tmpPath := strings.TrimSuffix(clipPath, filepath.Ext(clipPath)) + "_reencoded.mp4"

	// One probe serves both the fast-path codec check and the duration fallback.
	fastPath := trimmedVTT == "" && !gif
	if info == nil && (fastPath || expectedDurationMS <= 0) {
		info, _ = media.ProbeContext(ctx, clipPath)
	}

	// Fast path: no subtitles, no gif -> try ultra-fast remux if already Apple/H.264/AAC compatible and under size limit.
	if fastPath && isAppleCompatible(info) {
		err := copyFirstStreams(ctx, clipPath, tmpPath)
		if err == nil {
			if fi, serr := os.Stat(tmpPath); serr == nil && fi.Size() > 0 && fi.Size() <= maxSizeBytes {
				return tmpPath, nil
			}
		} else {
			s.logger.Debug("fast remux fallback to full reencode", slog.Any("error", err))
		}
		_ = os.Remove(tmpPath)
	}

	durationSec := expectedDurationMS / 1000.0
	if durationSec <= 0 && info != nil {
		durationSec = info.VideoDuration
	}
	maxVideoKbps := calculateBitrateCapKbps(durationSec, opts.AudioBitrate, opts.MaxFileMB, gif)

	baseArgs := append([]string{"-y", "-nostdin", "-i", clipPath}, firstStreams...)
	var vfilters []string
	if trimmedVTT != "" {
		vfilters = append(vfilters, fmt.Sprintf("subtitles=%s:force_style=%s", escapeFilterPath(trimmedVTT), subtitleStyle))
	}
	if maxVideoKbps > 0 && maxVideoKbps < 2800 {
		vfilters = append(vfilters, "scale=w='min(iw,if(gt(ih,iw),720,1280))':h='min(ih,if(gt(ih,iw),1280,720))':force_original_aspect_ratio=decrease:force_divisible_by=2")
	} else {
		vfilters = append(vfilters, "scale=trunc(iw/2)*2:trunc(ih/2)*2")
	}
	baseArgs = append(baseArgs, "-vf", strings.Join(vfilters, ","))
	if gif {
		baseArgs = append(baseArgs, "-an")
	} else {
		baseArgs = append(baseArgs, "-c:a", "aac", "-b:a", opts.AudioBitrate)
	}
	baseArgs = append(baseArgs,
		"-c:v", "libx264",
		"-crf", opts.CRF,
		"-preset", opts.Preset,
		"-pix_fmt", "yuv420p",
	)

	// CRF alone ignores the size budget, so always cap it with the computed maxrate; one corrective retry absorbs VBV overshoot.
	capKbps := int(maxVideoKbps)
	for attempt := 0; ; attempt++ {
		args := append([]string{}, baseArgs...)
		if maxVideoKbps > 0 {
			args = append(args,
				"-maxrate", fmt.Sprintf("%dk", capKbps),
				"-bufsize", fmt.Sprintf("%dk", capKbps*2),
			)
		}
		args = append(args, "-movflags", "+faststart", tmpPath)

		s.logger.Info("ffmpeg re-encode starting",
			slog.String("input", clipPath),
			slog.Bool("burn_subs", trimmedVTT != ""),
			slog.String("crf", opts.CRF),
			slog.String("preset", opts.Preset),
			slog.String("audio_bitrate", opts.AudioBitrate),
			slog.Float64("max_video_kbps", float64(capKbps)),
			slog.Int("attempt", attempt))
		if err := runFFmpeg(ctx, args, expectedDurationMS, onProgress); err != nil {
			_ = os.Remove(tmpPath)
			return "", err
		}

		fi, serr := os.Stat(tmpPath)
		if serr != nil || fi.Size() <= maxSizeBytes || attempt >= 1 || capKbps <= 500 {
			break
		}
		// rescale the cap by the measured overshoot and encode once more
		capKbps = max(int(float64(capKbps)*float64(maxSizeBytes)/float64(fi.Size())*0.97), 500)
		s.logger.Info("re-encode overshot the size budget, retrying with lower cap", slog.Int("cap_kbps", capKbps), slog.Int64("bytes", fi.Size()))
	}

	if err := checkFileSize(tmpPath, maxSizeBytes); err != nil {
		return "", err
	}
	return tmpPath, nil
}

var firstStreams = []string{"-map", "0:v:0?", "-map", "0:a:0?"}

func copyFirstStreams(ctx context.Context, in, out string) error {
	args := append([]string{"-y", "-nostdin", "-i", in}, firstStreams...)
	return runFFmpeg(ctx, append(args, "-c", "copy", "-movflags", "+faststart", out), 0, nil)
}

// isAppleCompatible reports whether a probed file is H.264 (yuv420p) with AAC or no audio.
func isAppleCompatible(info *media.Info) bool {
	return info != nil && info.VideoCodec == "h264" &&
		(info.PixFmt == "" || info.PixFmt == "yuv420p") &&
		(info.AudioCodec == "" || info.AudioCodec == "aac")
}

func (s *Service) ExtractAudioMP3(ctx context.Context, inputPath, outMP3Path string, expectedDurationMS float64, onProgress func(ProgressUpdate)) error {
	tmpMP3 := strings.TrimSuffix(outMP3Path, ".mp3") + "_tmp.mp3"
	args := []string{"-y", "-nostdin", "-i", inputPath, "-vn", "-c:a", "libmp3lame", "-b:a", "192k", tmpMP3}
	if err := runFFmpeg(ctx, args, expectedDurationMS, onProgress); err != nil {
		_ = os.Remove(tmpMP3)
		return fmt.Errorf("mp3 extract: %w", err)
	}
	return os.Rename(tmpMP3, outMP3Path)
}

// escapeFilterPath normalizes a subtitle path for ffmpeg filter syntax: backslashes become slashes and Windows drive colons are escaped.
func escapeFilterPath(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	p = strings.ReplaceAll(p, ":", "\\:")
	return p
}
