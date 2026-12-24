package downloader

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// ParseNetscapeCookies reads cookies from Netscape cookies.txt content; comments, blank and short lines are skipped.
func ParseNetscapeCookies(content string) []*http.Cookie {
	var out []*http.Cookie
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 6 {
			continue
		}
		c := &http.Cookie{
			Domain:   f[0],
			HttpOnly: strings.EqualFold(f[1], "true"),
			Path:     f[2],
			Secure:   strings.EqualFold(f[3], "true"),
			Name:     f[5],
		}
		if len(f) > 6 {
			c.Value = f[6]
		}
		if exp, err := strconv.ParseFloat(f[4], 64); err == nil && exp > 0 {
			c.Expires = time.Unix(int64(exp), 0)
		}
		out = append(out, c)
	}
	return out
}

func (s *Service) prepareCookieFile(ctx context.Context, domain string) (string, func(), error) {
	noop := func() {}
	if s.cookies == nil {
		return "", noop, fmt.Errorf("cookie repository is not configured")
	}
	cookie, err := s.cookies.GetByDomain(ctx, domain)
	if err != nil {
		return "", noop, err
	}
	if cookie == nil || cookie.Content == "" {
		return "", noop, fmt.Errorf("no cookies stored for %s", domain)
	}
	f, err := os.CreateTemp("", "ytdlp-cookies-*.txt")
	if err != nil {
		return "", noop, err
	}
	if _, err := f.WriteString(cookie.Content); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return "", noop, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(f.Name())
		return "", noop, err
	}
	cleanup := func() { _ = os.Remove(f.Name()) }
	return f.Name(), cleanup, nil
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
