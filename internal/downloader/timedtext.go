package downloader

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// timedtext downloads YouTube subtitle tracks; it keeps one visitorData session and the PO token bound to it.
type timedtext struct {
	mu          sync.Mutex
	visitorData string
	poToken     string
}

// postJSON POSTs body as JSON within timeout and decodes a 200 response into out.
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

// sessionVisitorData fetches a session visitorData via an anonymous innertube player call.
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
	if t.visitorData == vd { // keep the pot only while its visitorData is still current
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

// buildTimedtextURL appends PO token, fmt and player client params to a baseUrl; signature-covered params pass through untouched.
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

// isVTT reports whether the payload looks like a WebVTT document.
func isVTT(body []byte) bool {
	return strings.HasPrefix(strings.TrimSpace(string(body)), "WEBVTT") || strings.Contains(string(body), "-->")
}

// fetchTimedtext GETs a timedtext URL and returns the raw body, failing on non-200 status.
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
			for _, c := range ParseNetscapeCookies(string(data)) {
				req.AddCookie(c)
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
		return io.ReadAll(resp.Body)
	case http.StatusTooManyRequests:
		return nil, fmt.Errorf("HTTP %d: %w", resp.StatusCode, errRateLimited)
	}
	return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
}

// forgetToken drops cached PO tokens and visitorData so the next call fetches fresh ones.
func (t *timedtext) forgetToken() {
	t.mu.Lock()
	t.visitorData, t.poToken = "", ""
	t.mu.Unlock()
}

// download fetches a timedtext track (vtt first, then json3->vtt), retrying once with a fresh pot on empty bodies.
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

// trySubtitleFetch tries the track as vtt, then as json3 converted to vtt.
func trySubtitleFetch(ctx context.Context, rawURL, pot, cookieFile, outPath string) error {
	vttBody, err := fetchTimedtext(ctx, buildTimedtextURL(rawURL, pot, "vtt"), cookieFile)
	if err == nil && isVTT(vttBody) {
		return os.WriteFile(outPath, vttBody, 0644)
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
	return os.WriteFile(outPath, vtt, 0644)
}

// withTranslationLang asks timedtext for YouTube's machine translation of the track into lang.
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
