package downloader

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

var cdnLabel = regexp.MustCompile("^sn-[a-zA-Z0-9-]+$")
var serverNumber = regexp.MustCompile("^[0-9]+$")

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
	if !cdnLabel.MatchString(cdn) {
		return "", "", "", false
	}
	return prefix, cdn, domain, true
}

// fallbackHost is the host of u's file on another CDN; its server number is in "fvip" and differs from the primary's.
func fallbackHost(u *url.URL, prefix, cdn, suffix string) string {
	if fvip := u.Query().Get("fvip"); serverNumber.MatchString(fvip) {
		prefix = strings.TrimRight(prefix, "0123456789-") + fvip + "---"
	}
	return prefix + cdn + suffix
}

func eachFormat(doc map[string]any, f func(format map[string]any, u *url.URL)) {
	visit := func(m map[string]any) {
		rawURL, _ := m["url"].(string)
		if u, err := url.Parse(rawURL); err == nil && rawURL != "" {
			f(m, u)
		}
	}
	visit(doc)
	for _, key := range []string{"formats", "requested_formats"} {
		list, _ := doc[key].([]any)
		for _, item := range list {
			if m, ok := item.(map[string]any); ok {
				visit(m)
			}
		}
	}
}

// extractFallbackCDNs collects alternative CDN names from the "mn" query parameter of googlevideo format URLs.
func extractFallbackCDNs(rawJSON []byte) []cdnCandidate {
	var doc map[string]any
	if err := json.Unmarshal(rawJSON, &doc); err != nil {
		return nil
	}

	var out []cdnCandidate
	seen := make(map[string]struct{})

	eachFormat(doc, func(_ map[string]any, u *url.URL) {
		prefix, primary, suffix, ok := parseGooglevideoHost(u.Hostname())
		if !ok {
			return
		}
		for part := range strings.SplitSeq(u.Query().Get("mn"), ",") {
			cdn := strings.TrimSpace(part)
			if cdn == primary || !cdnLabel.MatchString(cdn) {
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
	})
	return out
}

// rewriteInfoJSONCDN rewrites googlevideo.com format URLs whose "mn" parameter includes targetCDN.
func rewriteInfoJSONCDN(rawJSON []byte, targetCDN string) ([]byte, int, error) {
	var doc map[string]any
	if err := json.Unmarshal(rawJSON, &doc); err != nil {
		return nil, 0, fmt.Errorf("parse info json: %w", err)
	}

	replaced := 0
	eachFormat(doc, func(format map[string]any, u *url.URL) {
		prefix, primary, suffix, ok := parseGooglevideoHost(u.Hostname())
		if !ok || primary == targetCDN || !slices.Contains(strings.Split(u.Query().Get("mn"), ","), targetCDN) {
			return
		}
		u.Host = fallbackHost(u, prefix, targetCDN, suffix)
		format["url"] = u.String()
		replaced++
	})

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

func (y *ytdlp) videoInfo(ctx context.Context, o dlOpts) (data []byte, cached bool, err error) {
	if len(o.info) > 0 {
		return o.info, true, nil
	}
	if o.infoPath != "" {
		if data, err := os.ReadFile(o.infoPath); err == nil && json.Valid(data) {
			return data, true, nil
		}
	}
	var extra []string
	if o.otherClients {
		extra = fallbackFetchArgs()
	}
	data, err = y.infoJSON(ctx, o.req.URL, o.cookie, extra...)
	return data, false, err
}

func (y *ytdlp) downloadWithInfoJSON(ctx context.Context, o dlOpts, data []byte) error {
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

	o.loadInfo = tmpPath
	return y.downloadOnce(ctx, o)
}

func (y *ytdlp) tryFallbackCDNs(ctx context.Context, o dlOpts, rawJSON []byte, candidates []cdnCandidate) error {
	var lastErr error
	for _, c := range candidates {
		if !probeCDNHost(ctx, c.probeURL) {
			y.logger.Info("fallback CDN unreachable, skipping", slog.String("cdn", c.cdn), slog.String("probe_url", c.probeURL))
			continue
		}

		rewritten, n, err := rewriteInfoJSONCDN(rawJSON, c.cdn)
		if err != nil || n == 0 {
			continue
		}

		y.logger.Info("downloading with alternative CDN",
			slog.String("url", o.req.URL),
			slog.String("cdn", c.cdn),
			slog.Int("rewritten_urls", n))

		if dlErr := y.downloadWithInfoJSON(ctx, o, rewritten); dlErr == nil {
			return nil
		} else {
			if permanent(dlErr) {
				return dlErr
			}
			lastErr = dlErr
		}
	}
	if lastErr != nil {
		return lastErr
	}
	return fmt.Errorf("no reachable fallback CDNs")
}

func (y *ytdlp) downloadFallbackFirst(ctx context.Context, o dlOpts) error {
	rawJSON, cached, err := y.videoInfo(ctx, o)
	if err != nil {
		y.logger.Warn("failed to fetch info json for CDN selection, falling back to direct download", slog.Any("error", err))
		return y.downloadOnce(ctx, o)
	}

	candidates := extractFallbackCDNs(rawJSON)
	if len(candidates) > 0 {
		if fbErr := y.tryFallbackCDNs(ctx, o, rawJSON, candidates); fbErr == nil {
			return nil
		} else if permanent(fbErr) {
			return fbErr
		} else {
			y.logger.Warn("alternative CDNs failed, trying primary CDN last",
				slog.String("url", o.req.URL),
				slog.Any("error", fbErr))
		}
	}
	err = y.downloadWithInfoJSON(ctx, o, rawJSON)
	if err != nil && cached && ctx.Err() == nil && !errors.Is(err, errIncompleteStream) && !permanent(err) {
		y.logger.Warn("download from the saved info json failed, asking YouTube again", slog.String("url", o.req.URL), slog.Any("error", err))
		o.infoPath, o.info = "", nil
		return y.downloadFallbackFirst(ctx, o)
	}
	return err
}

func (y *ytdlp) downloadWithFallbackCDN(ctx context.Context, o dlOpts, origErr error) error {
	y.logger.Warn("googlevideo download timed out, trying fallback CDN",
		slog.String("url", o.req.URL),
		slog.Any("error", origErr))

	rawJSON, cached, err := y.videoInfo(ctx, o)
	if err != nil {
		y.logger.Warn("failed to fetch info json for CDN fallback", slog.Any("error", err))
		return origErr
	}

	err = origErr
	if candidates := extractFallbackCDNs(rawJSON); len(candidates) > 0 {
		err = y.tryFallbackCDNs(ctx, o, rawJSON, candidates)
	}
	if err != nil && cached && ctx.Err() == nil && !errors.Is(err, errIncompleteStream) && !permanent(err) {
		o.infoPath, o.info = "", nil // the saved URLs may have expired, so ask YouTube for new ones
		return y.downloadWithFallbackCDN(ctx, o, origErr)
	}
	return err
}
