package downloader

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type timedtext struct {
	mu          sync.Mutex
	visitorData string
	poToken     string
}

func postJSON(ctx context.Context, url string, timeout time.Duration, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (t *timedtext) sessionVisitorData(ctx context.Context) string {
	t.mu.Lock()
	vd := t.visitorData
	t.mu.Unlock()
	if vd != "" {
		return vd
	}
	var out struct {
		ResponseContext struct {
			VisitorData string `json:"visitorData"`
		} `json:"responseContext"`
	}
	body := map[string]any{"context": map[string]any{"client": map[string]string{
		"clientName":    "WEB",
		"clientVersion": "2.20260918.00.00",
		"hl":            "en",
	}}}
	if postJSON(ctx, "https://www.youtube.com/youtubei/v1/player?key=AIzaSyAO_FJ2SlqU8Q4STEHLGCilw_Y9_11qcW8",
		10*time.Second, body, &out) != nil || out.ResponseContext.VisitorData == "" {
		return ""
	}
	t.mu.Lock()
	t.visitorData = out.ResponseContext.VisitorData
	t.mu.Unlock()
	return out.ResponseContext.VisitorData
}

// token asks the local bgutil provider for a PO token bound to the session visitorData; a video-bound pot is rejected by timedtext (prod-verified).
func (t *timedtext) token(ctx context.Context) string {
	base := strings.TrimRight(os.Getenv("BGUTIL_POT_URL"), "/")
	if base == "" {
		return ""
	}
	vd := t.sessionVisitorData(ctx)
	if vd == "" {
		return ""
	}
	t.mu.Lock()
	tok := t.poToken
	t.mu.Unlock()
	if tok != "" {
		return tok
	}
	var out struct {
		PoToken string `json:"poToken"`
	}
	if postJSON(ctx, base+"/get_pot", 10*time.Second, map[string]string{"content_binding": vd}, &out) != nil || out.PoToken == "" {
		return ""
	}
	t.mu.Lock()
	if t.visitorData == vd {
		t.poToken = out.PoToken
	}
	t.mu.Unlock()
	return out.PoToken
}

// timedtextPlayerParams are client params the real web player appends at request time; they sit outside the URL signature, and without them YouTube often returns an empty body.
var timedtextPlayerParams = map[string]string{
	"xorb": "2", "xobt": "3", "xovt": "3",
	"c": "WEB", "cver": "2.20260918.00.00", "cplayer": "UNIPLAYER",
	"cbr": "Firefox", "cbrver": "152.0",
	"cos": "Windows", "cosver": "10.0", "cplatform": "DESKTOP",
}

func buildTimedtextURL(rawURL, pot, format string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	q := u.Query()
	q.Del("fmt")
	q.Del("pot")
	q.Del("potc")
	if pot != "" {
		q.Set("pot", pot)
		q.Set("potc", "1")
	}
	q.Set("fmt", format)
	for k, v := range timedtextPlayerParams {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func isVTT(body []byte) bool {
	return bytes.HasPrefix(bytes.TrimLeft(body, "\ufeff \t\r\n"), []byte("WEBVTT"))
}

func fetchTimedtext(ctx context.Context, rawURL, cookieFile string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")

	if cookieFile != "" {
		if data, err := os.ReadFile(cookieFile); err == nil {
			if jar, err := cookiejar.New(nil); err == nil {
				now := time.Now()
				for _, c := range ParseNetscapeCookies(string(data)) {
					if !c.Expires.IsZero() && c.Expires.Before(now) {
						continue
					}
					scheme := "https"
					if !c.Secure {
						scheme = "http"
					}
					domain := strings.TrimPrefix(c.Domain, ".")
					// The jar treats any Domain attribute as covering subdomains, so a host-only cookie must have none.
					if domain == c.Domain {
						c.Domain = ""
					}
					path := c.Path
					if path == "" {
						path = "/"
					}
					cu := &url.URL{Scheme: scheme, Host: domain, Path: path}
					jar.SetCookies(cu, []*http.Cookie{c})
				}
				for _, c := range jar.Cookies(req.URL) {
					req.AddCookie(c)
				}
			}
		}
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("http error: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusOK:
		const maxSubtitleBytes = 10 << 20
		return io.ReadAll(io.LimitReader(resp.Body, maxSubtitleBytes))
	case http.StatusTooManyRequests:
		return nil, fmt.Errorf("HTTP %d: %w", resp.StatusCode, errRateLimited)
	}
	return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
}

func (t *timedtext) forgetToken() {
	t.mu.Lock()
	t.visitorData, t.poToken = "", ""
	t.mu.Unlock()
}

func (t *timedtext) download(ctx context.Context, rawURL, cookieFile, outPath string) error {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		lastErr = trySubtitleFetch(ctx, rawURL, t.token(ctx), cookieFile, outPath)
		if lastErr == nil {
			return nil
		}
		t.forgetToken()
	}
	return lastErr
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func trySubtitleFetch(ctx context.Context, rawURL, pot, cookieFile, outPath string) error {
	vttBody, err := fetchTimedtext(ctx, buildTimedtextURL(rawURL, pot, "vtt"), cookieFile)
	if err == nil && isVTT(vttBody) {
		return writeFileAtomic(outPath, vttBody, 0644)
	}
	body, jerr := fetchTimedtext(ctx, buildTimedtextURL(rawURL, pot, "json3"), cookieFile)
	vtt, cerr := json3ToVTT(body)
	switch {
	case jerr != nil && err != nil:
		return err
	case jerr != nil:
		return fmt.Errorf("invalid vtt content: %s: %w", truncate(string(vttBody), 200), errSubsNotServed)
	case cerr != nil && err != nil:
		return err
	case cerr != nil:
		return fmt.Errorf("invalid vtt content: %s (%v): %w", truncate(string(vttBody), 200), cerr, errSubsNotServed)
	}
	return writeFileAtomic(outPath, vtt, 0644)
}

func withTranslationLang(rawURL, lang string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	q := u.Query()
	q.Set("tlang", lang)
	u.RawQuery = q.Encode()
	return u.String()
}
