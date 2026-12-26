// Package media inspects media files with ffprobe.
package media

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Info is what one ffprobe run reports about a file. Codec names are lower-case;
// durations are seconds, stream durations fall back to the container duration.
type Info struct {
	VideoCodec     string
	PixFmt         string
	AudioCodec     string
	Width          int
	Height         int
	VideoDuration  float64
	AudioDuration  float64
	FormatDuration float64
}

type probeOutput struct {
	Streams []struct {
		CodecType string `json:"codec_type"`
		CodecName string `json:"codec_name"`
		PixFmt    string `json:"pix_fmt"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		Duration  string `json:"duration"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

// Probe runs ffprobe once and returns the first video and audio stream details.
func Probe(path string) (*Info, error) {
	return ProbeContext(context.Background(), path)
}

func ProbeContext(ctx context.Context, path string) (*Info, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	bin := "ffprobe"
	if ff := os.Getenv("FFMPEG_BINARY"); ff != "" {
		bin = filepath.Join(filepath.Dir(ff), strings.Replace(filepath.Base(ff), "ffmpeg", "ffprobe", 1))
		if bin == ff {
			bin = filepath.Join(filepath.Dir(ff), "ffprobe")
		}
	}
	cmd := exec.CommandContext(ctx, bin, "-v", "error", "-of", "json", "-show_streams", "-show_format", path)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("ffprobe %s: %w", path, err)
	}
	return parseProbe(out)
}

func parseProbe(data []byte) (*Info, error) {
	var p probeOutput
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("parse ffprobe output: %w", err)
	}
	info := &Info{FormatDuration: seconds(p.Format.Duration)}
	var videoSeen, audioSeen bool
	for _, s := range p.Streams {
		d := seconds(s.Duration)
		switch s.CodecType {
		case "video":
			if !videoSeen {
				videoSeen = true
				info.VideoCodec = strings.ToLower(s.CodecName)
				info.PixFmt = strings.ToLower(s.PixFmt)
				info.Width, info.Height = s.Width, s.Height
			}
			if info.VideoDuration == 0 {
				info.VideoDuration = d
			}
		case "audio":
			if !audioSeen {
				audioSeen = true
				info.AudioCodec = strings.ToLower(s.CodecName)
			}
			if info.AudioDuration == 0 {
				info.AudioDuration = d
			}
		}
	}
	if info.VideoDuration == 0 {
		info.VideoDuration = info.FormatDuration
	}
	if info.AudioDuration == 0 {
		info.AudioDuration = info.FormatDuration
	}
	return info, nil
}

// seconds parses an ffprobe duration ("12.345000", "N/A", ""); unknown or non-positive values are 0.
func seconds(s string) float64 {
	d, err := strconv.ParseFloat(s, 64)
	if err != nil || d <= 0 || math.IsNaN(d) || math.IsInf(d, 0) {
		return 0
	}
	return d
}
