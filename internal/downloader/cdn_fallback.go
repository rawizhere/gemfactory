package downloader

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

const cdnProbeTimeout = 4 * time.Second

type cdnCandidate struct {
	cdn      string
	probeURL string
}

// isGooglevideoNetworkError reports whether err is a network/timeout failure talking to googlevideo.com.
func isGooglevideoNetworkError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "googlevideo.com") {
		return false
	}
	return strings.Contains(msg, "timed out") ||
		strings.Contains(msg, "timeout") ||
		strings.Contains(msg, "connection") ||
		strings.Contains(msg, "end of file")
}

// parseGooglevideoHost splits a host like "rr4---sn-jvhnu5g-n8vr.googlevideo.com"
// into prefix ("rr4---"), cdn ("sn-jvhnu5g-n8vr"), and suffix (".googlevideo.com").
func parseGooglevideoHost(host string) (prefix, cdn, suffix string, ok bool) {
	const domain = ".googlevideo.com"
	if !strings.HasSuffix(host, domain) {
		return "", "", "", false
	}
	base := strings.TrimSuffix(host, domain)
	idx := strings.Index(base, "---")
	if idx < 0 {
		return "", "", "", false
	}
	prefix = base[:idx+3]
	cdn = base[idx+3:]
	if !strings.HasPrefix(cdn, "sn-") {
		return "", "", "", false
	}
	return prefix, cdn, domain, true
}

// fallbackHost is the host of u's file on another CDN; its server number is in "fvip" and differs from the primary's.
func fallbackHost(u *url.URL, prefix, cdn, suffix string) string {
	if fvip := u.Query().Get("fvip"); fvip != "" {
		prefix = strings.TrimRight(prefix, "0123456789-") + fvip + "---"
	}
	return prefix + cdn + suffix
}

// extractFallbackCDNs collects alternative CDN names from the "mn" query parameter of googlevideo format URLs.
func extractFallbackCDNs(rawJSON []byte) []cdnCandidate {
	var doc map[string]any
	if err := json.Unmarshal(rawJSON, &doc); err != nil {
		return nil
	}

	var out []cdnCandidate
	seen := make(map[string]struct{})

	collectFromURL := func(rawURL string) {
		u, err := url.Parse(rawURL)
		if err != nil {
			return
		}
		prefix, primary, suffix, ok := parseGooglevideoHost(u.Hostname())
		if !ok {
			return
		}
		mn := u.Query().Get("mn")
		if mn == "" {
			return
		}
		for part := range strings.SplitSeq(mn, ",") {
			cdn := strings.TrimSpace(part)
			if cdn == "" || cdn == primary || !strings.HasPrefix(cdn, "sn-") {
				continue
			}
			if _, exists := seen[cdn]; exists {
				continue
			}
			seen[cdn] = struct{}{}
			out = append(out, cdnCandidate{
				cdn:      cdn,
				probeURL: "https://" + fallbackHost(u, prefix, cdn, suffix) + "/generate_204",
			})
		}
	}

	if rawURL, ok := doc["url"].(string); ok {
		collectFromURL(rawURL)
	}
	for _, key := range []string{"formats", "requested_formats"} {
		list, ok := doc[key].([]any)
		if !ok {
			continue
		}
		for _, item := range list {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if rawURL, ok := m["url"].(string); ok {
				collectFromURL(rawURL)
			}
		}
	}
	return out
}

// rewriteInfoJSONCDN rewrites googlevideo.com format URLs whose "mn" parameter includes targetCDN.
func rewriteInfoJSONCDN(rawJSON []byte, targetCDN string) ([]byte, int, error) {
	var doc map[string]any
	if err := json.Unmarshal(rawJSON, &doc); err != nil {
		return nil, 0, fmt.Errorf("parse info json: %w", err)
	}

	replaced := 0
	rewriteURL := func(rawURL string) string {
		u, err := url.Parse(rawURL)
		if err != nil {
			return rawURL
		}
		prefix, primary, suffix, ok := parseGooglevideoHost(u.Hostname())
		if !ok || primary == targetCDN {
			return rawURL
		}
		mn := u.Query().Get("mn")
		if mn == "" {
			return rawURL
		}
		if !slices.Contains(strings.Split(mn, ","), targetCDN) {
			return rawURL
		}
		u.Host = fallbackHost(u, prefix, targetCDN, suffix)
		replaced++
		return u.String()
	}

	if rawURL, ok := doc["url"].(string); ok {
		doc["url"] = rewriteURL(rawURL)
	}
	for _, key := range []string{"formats", "requested_formats"} {
		list, ok := doc[key].([]any)
		if !ok {
			continue
		}
		for _, item := range list {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if rawURL, ok := m["url"].(string); ok {
				m["url"] = rewriteURL(rawURL)
			}
		}
	}

	encoded, err := json.Marshal(doc)
	if err != nil {
		return nil, 0, fmt.Errorf("encode info json: %w", err)
	}
	return encoded, replaced, nil
}

func probeCDNHost(ctx context.Context, probeURL string) bool {
	probeCtx, cancel := context.WithTimeout(ctx, cdnProbeTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodHead, probeURL, nil)
	if err != nil {
		return false
	}
	client := &http.Client{Timeout: cdnProbeTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode < 500
}

func (s *Service) fetchInfoJSON(ctx context.Context, o dlOpts) ([]byte, error) {
	bin, err := YTDLPBinary()
	if err != nil {
		return nil, err
	}
	args := append(s.baseYTDLPArgs(ctx, o.cookie), "-J")
	if o.fallback {
		args = append(args, fallbackFetchArgs()...)
	}
	args = append(args, "--", o.req.URL)
	out, err := exec.CommandContext(ctx, bin, args...).Output()
	if err != nil {
		return nil, fmt.Errorf("yt-dlp -J failed: %w", err)
	}
	return out, nil
}

func (s *Service) downloadWithInfoJSON(ctx context.Context, o dlOpts, data []byte) error {
	tmpFile, err := os.CreateTemp("", "gemfactory-info-*.json")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	defer func() { _ = os.Remove(tmpPath) }()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}

	fbOpts := o
	fbOpts.infoJSONPath = tmpPath
	return s.downloadOnce(ctx, fbOpts)
}

func (s *Service) tryFallbackCDNs(ctx context.Context, o dlOpts, rawJSON []byte, candidates []cdnCandidate) error {
	var lastErr error
	for _, c := range candidates {
		if !probeCDNHost(ctx, c.probeURL) {
			s.logger.Info("fallback CDN unreachable, skipping", slog.String("cdn", c.cdn), slog.String("probe_url", c.probeURL))
			continue
		}

		rewritten, n, err := rewriteInfoJSONCDN(rawJSON, c.cdn)
		if err != nil || n == 0 {
			continue
		}

		s.logger.Info("downloading with alternative CDN",
			slog.String("url", o.req.URL),
			slog.String("cdn", c.cdn),
			slog.Int("rewritten_urls", n))

		if dlErr := s.downloadWithInfoJSON(ctx, o, rewritten); dlErr == nil {
			return nil
		} else {
			lastErr = dlErr
		}
	}
	if lastErr != nil {
		return lastErr
	}
	return fmt.Errorf("no reachable fallback CDNs")
}

func (s *Service) downloadFallbackFirst(ctx context.Context, o dlOpts) error {
	rawJSON, err := s.fetchInfoJSON(ctx, o)
	if err != nil {
		s.logger.Warn("failed to fetch info json for CDN selection, falling back to direct download", slog.Any("error", err))
		return s.downloadOnce(ctx, o)
	}

	candidates := extractFallbackCDNs(rawJSON)
	if len(candidates) > 0 {
		if fbErr := s.tryFallbackCDNs(ctx, o, rawJSON, candidates); fbErr == nil {
			return nil
		} else {
			s.logger.Warn("alternative CDNs failed, trying primary CDN last",
				slog.String("url", o.req.URL),
				slog.Any("error", fbErr))
		}
	}
	return s.downloadWithInfoJSON(ctx, o, rawJSON)
}

func (s *Service) downloadWithFallbackCDN(ctx context.Context, o dlOpts, origErr error) error {
	s.logger.Warn("googlevideo download timed out, trying fallback CDN",
		slog.String("url", o.req.URL),
		slog.Any("error", origErr))

	rawJSON, err := s.fetchInfoJSON(ctx, o)
	if err != nil {
		s.logger.Warn("failed to fetch info json for CDN fallback", slog.Any("error", err))
		return origErr
	}

	candidates := extractFallbackCDNs(rawJSON)
	if len(candidates) == 0 {
		return origErr
	}

	if err := s.tryFallbackCDNs(ctx, o, rawJSON, candidates); err != nil {
		return err
	}
	return nil
}
