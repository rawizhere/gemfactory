package downloader

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"gemfactory/internal/media"
)

const (
	tikwmAPI             = "https://www.tikwm.com/api/video/task/"
	tikwmReadyTimeout    = 40 * time.Second
	tikwmPollInterval    = 1500 * time.Millisecond
	tikwmDownloadTimeout = 10 * time.Minute
	tikwmMaxBytes        = 1 << 30
)

func (s *Service) makeTikTokOriginal(ctx context.Context, c *clipJob) error {
	original := strings.TrimSuffix(c.raw, ".mp4") + "_original.mp4"
	defer func() { _ = os.Remove(original) }()
	s.setStage(c.job, StageDownload, "")
	if err := s.fetchTikTokOriginal(ctx, c, original); err != nil {
		return err
	}
	s.setStage(c.job, StageReencode, "")
	final, err := s.ReencodeWithSubs(ctx, original, "", false, 0, nil, nil)
	if err != nil {
		return err
	}
	return os.Rename(final, c.path)
}

// fetchTikTokOriginal saves the file the author uploaded; TikTok's own page offers only smaller re-encoded copies.
func (s *Service) fetchTikTokOriginal(ctx context.Context, c *clipJob, out string) error {
	// Short links carry the ID of whoever shared them, so only the public video address is sent.
	page, err := ParseMediaURL(c.meta.WebpageURL)
	if err != nil || page.Platform != "tiktok" {
		return fmt.Errorf("no public video address in metadata: %q", c.meta.WebpageURL)
	}
	link, err := s.tikwmOriginal(ctx, page.CanonicalURL)
	if err != nil {
		return err
	}
	if err := downloadTikTokOriginal(ctx, link, out); err != nil {
		return fmt.Errorf("download original: %w", err)
	}
	info, err := media.ProbeContext(ctx, out)
	if err != nil {
		return err
	}
	if info.VideoCodec == "" || info.AudioCodec == "" || c.meta.Duration > 0 && info.VideoDuration < c.meta.Duration-2 {
		return fmt.Errorf("original is incomplete: video %q, audio %q, %.1f of %.1f s", info.VideoCodec, info.AudioCodec, info.VideoDuration, c.meta.Duration)
	}
	s.logger.Info("tiktok original downloaded", slog.String("job", c.id), slog.Int("width", info.Width),
		slog.Int("height", info.Height), slog.String("codec", info.VideoCodec))
	return nil
}

func downloadTikTokOriginal(ctx context.Context, link, out string) error {
	client := &http.Client{Transport: httpClient.Transport, Timeout: tikwmDownloadTimeout}
	resp, err := fetchWith(ctx, client, link)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	return saveBody(http.MaxBytesReader(nil, resp.Body, tikwmMaxBytes), out)
}

func (s *Service) tikwmOriginal(ctx context.Context, pageURL string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, tikwmReadyTimeout)
	defer cancel()

	form := url.Values{"url": {pageURL}, "web": {"1"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tikwmAPI+"submit", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var task struct {
		ID string `json:"task_id"`
	}
	if err := tikwmCall(req, &task); err != nil {
		return "", err
	}
	if task.ID == "" {
		return "", errors.New("tikwm: no task ID")
	}

	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, tikwmAPI+"result?task_id="+url.QueryEscape(task.ID), nil)
		if err != nil {
			return "", err
		}
		var result struct {
			Status int `json:"status"`
			Detail struct {
				PlayURL string `json:"play_url"`
			} `json:"detail"`
		}
		if err := tikwmCall(req, &result); err != nil {
			return "", err
		}
		if link := result.Detail.PlayURL; link != "" {
			if !strings.HasPrefix(link, "https://") {
				return "", errors.New("tikwm: unexpected file address")
			}
			return link, nil
		}
		if result.Status >= 2 {
			return "", fmt.Errorf("tikwm: task ended with status %d and no file", result.Status)
		}
		if err := s.ytdlp.wait(ctx, tikwmPollInterval); err != nil {
			return "", fmt.Errorf("tikwm: original is not ready: %w", err)
		}
	}
}

func tikwmCall(req *http.Request, data any) error {
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("tikwm: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("tikwm: HTTP %d", resp.StatusCode)
	}
	var body struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return fmt.Errorf("tikwm: parse response: %w", err)
	}
	if body.Code != 0 {
		return fmt.Errorf("tikwm: code %d: %s", body.Code, body.Msg)
	}
	if err := json.Unmarshal(body.Data, data); err != nil {
		return fmt.Errorf("tikwm: parse data: %w", err)
	}
	return nil
}
