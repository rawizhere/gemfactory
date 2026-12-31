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

// NetscapeLine is one cookie row of a Netscape cookies.txt file.
type NetscapeLine struct {
	Raw      string
	HTTPOnly bool
	// Fields are domain, include subdomains, path, secure, expiry, name and value.
	Fields [7]string
}

// Expires returns the cookie expiry, zero for a session cookie.
func (l NetscapeLine) Expires() (time.Time, error) {
	// Some browser extensions export fractional seconds.
	exp, err := strconv.ParseFloat(strings.TrimSpace(l.Fields[4]), 64)
	if err != nil {
		return time.Time{}, err
	}
	if !(exp >= 0 && exp < 1<<53) {
		return time.Time{}, fmt.Errorf("cookie expiry %q is out of range", l.Fields[4])
	}
	if exp == 0 {
		return time.Time{}, nil
	}
	return time.Unix(int64(exp), 0), nil
}

// SplitNetscape returns the cookie rows of Netscape cookies.txt content; comments, blank and malformed lines are skipped.
func SplitNetscape(content string) []NetscapeLine {
	var out []NetscapeLine
	for raw := range strings.SplitSeq(content, "\n") {
		raw = strings.TrimRight(raw, "\r")
		line, httpOnly := strings.CutPrefix(strings.TrimLeft(raw, " "), "#HttpOnly_")
		if strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) == 6 {
			f = append(f, "")
		}
		if len(f) != 7 || strings.TrimSpace(f[0]) == "" {
			continue
		}
		out = append(out, NetscapeLine{Raw: raw, HTTPOnly: httpOnly, Fields: [7]string(f)})
	}
	return out
}

// ParseNetscapeCookies reads the valid cookies from Netscape cookies.txt content.
func ParseNetscapeCookies(content string) []*http.Cookie {
	var out []*http.Cookie
	for _, l := range SplitNetscape(content) {
		f := l.Fields
		exp, err := l.Expires()
		if err != nil || !strings.HasPrefix(f[2], "/") {
			continue
		}
		domain := strings.TrimPrefix(strings.ToLower(f[0]), ".")
		if strings.EqualFold(f[1], "true") {
			domain = "." + domain
		} else if !strings.EqualFold(f[1], "false") {
			continue
		}
		c := &http.Cookie{Domain: domain, HttpOnly: l.HTTPOnly, Path: f[2], Secure: strings.EqualFold(f[3], "true"), Name: f[5], Value: f[6], Expires: exp}
		if c.Valid() != nil || strings.TrimPrefix(domain, ".") == "" {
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
