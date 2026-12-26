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
		line, httpOnly := strings.CutPrefix(strings.TrimSuffix(line, "\r"), "#HttpOnly_")
		if strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 7 || f[0] == "" || !strings.HasPrefix(f[2], "/") {
			continue
		}
		exp, err := strconv.ParseInt(f[4], 10, 64)
		if err != nil || exp < 0 {
			continue
		}
		domain := strings.TrimPrefix(strings.ToLower(f[0]), ".")
		if strings.EqualFold(f[1], "true") {
			domain = "." + domain
		} else if !strings.EqualFold(f[1], "false") {
			continue
		}
		c := &http.Cookie{Domain: domain, HttpOnly: httpOnly, Path: f[2], Secure: strings.EqualFold(f[3], "true"), Name: f[5], Value: f[6]}
		if exp > 0 {
			c.Expires = time.Unix(exp, 0)
		}
		if c.Valid() != nil {
			continue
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
	src, _ := ParseMediaURL(raw)
	return src.CookieDomain
}
