package web

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"
)

var domainRe = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)+$`)

const (
	httpOnlyPrefix = "#HttpOnly_"
	netscapeHeader = "# Netscape HTTP Cookie File"
)

// siteBundle maps secondary auth/CDN domains to the primary site domain yt-dlp queries.
var siteBundle = map[string]string{
	"youtube.com":      "youtube.com",
	"youtu.be":         "youtube.com",
	"google.com":       "youtube.com",
	"googlevideo.com":  "youtube.com",
	"ytimg.com":        "youtube.com",
	"gstatic.com":      "youtube.com",
	"x.com":            "x.com",
	"twitter.com":      "x.com",
	"t.co":             "x.com",
	"twimg.com":        "x.com",
	"instagram.com":    "instagram.com",
	"cdninstagram.com": "instagram.com",
	"fbcdn.net":        "instagram.com",
	"tiktok.com":       "tiktok.com",
	"tiktokv.com":      "tiktok.com",
	"tiktokcdn.com":    "tiktok.com",
	"musical.ly":       "tiktok.com",
}

type netscapeEntry struct {
	raw     string
	domain  string
	expires time.Time
}

// parseNetscapeLines extracts cookie entries from tab-separated Netscape content, keeping #HttpOnly_ lines.
func parseNetscapeLines(content string) []netscapeEntry {
	var out []netscapeEntry
	for raw := range strings.SplitSeq(content, "\n") {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		parseLine := trimmed
		if strings.HasPrefix(parseLine, httpOnlyPrefix) {
			parseLine = strings.TrimPrefix(parseLine, httpOnlyPrefix)
		} else if strings.HasPrefix(parseLine, "#") {
			continue
		}
		fields := strings.Split(parseLine, "\t")
		if len(fields) < 6 {
			continue
		}
		domain := strings.TrimSpace(fields[0])
		if domain == "" {
			continue
		}
		entry := netscapeEntry{raw: line, domain: domain}
		if exp, err := strconv.ParseFloat(strings.TrimSpace(fields[4]), 64); err == nil && exp > 0 {
			entry.expires = time.Unix(int64(exp), 0)
		}
		out = append(out, entry)
	}
	return out
}

func effectiveDomain(raw string) string {
	d := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if !validDomain(d) {
		return ""
	}
	etld, err := publicsuffix.EffectiveTLDPlusOne(d)
	if err != nil || !validDomain(etld) {
		return ""
	}
	return etld
}

func bundleDomain(etld string) string {
	if target, ok := siteBundle[etld]; ok {
		return target
	}
	return etld
}

// partitionCookies splits a Netscape export by site bundle so auth helpers stay with their site without cross-site leaks.
func partitionCookies(content string) (domains []string, bundles map[string]string) {
	linesByBundle := map[string][]string{}
	for _, entry := range parseNetscapeLines(content) {
		etld := effectiveDomain(entry.domain)
		if etld == "" {
			continue
		}
		key := bundleDomain(etld)
		if _, exists := linesByBundle[key]; !exists {
			domains = append(domains, key)
		}
		linesByBundle[key] = append(linesByBundle[key], entry.raw)
	}
	bundles = make(map[string]string, len(linesByBundle))
	for key, lines := range linesByBundle {
		bundles[key] = netscapeHeader + "\n" + strings.Join(lines, "\n") + "\n"
	}
	return domains, bundles
}

func (s *Server) listCookies(w http.ResponseWriter, r *http.Request) {
	cookies, err := s.Cookies.GetAll(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}

	type cookieItem struct {
		Domain        string `json:"domain"`
		UpdatedAt     string `json:"updated_at"`
		CookieCount   int    `json:"cookie_count"`
		Health        string `json:"health"`
		ExpiresInDays int    `json:"expires_in_days"`
	}

	now := time.Now()
	out := make([]cookieItem, 0, len(cookies))

	for _, c := range cookies {
		rec, err := s.Cookies.GetByDomain(r.Context(), c.Domain)
		if err != nil || rec == nil {
			out = append(out, cookieItem{
				Domain:    c.Domain,
				UpdatedAt: c.UpdatedAt.Format("2006-01-02 15:04:05"),
				Health:    "unknown",
			})
			continue
		}

		count, health, days := cookieHealth(rec.Content, now)
		out = append(out, cookieItem{
			Domain:        c.Domain,
			UpdatedAt:     c.UpdatedAt.Format("2006-01-02 15:04:05"),
			CookieCount:   count,
			Health:        health,
			ExpiresInDays: days,
		})
	}

	writeJSON(w, http.StatusOK, out)
}

// cookieHealth summarizes a Netscape cookie file: expired, expiring_soon (within 7 days), valid, session, or empty.
func cookieHealth(content string, now time.Time) (count int, health string, days int) {
	entries := parseNetscapeLines(content)
	var minExp, maxExp time.Time
	for _, c := range entries {
		if c.expires.IsZero() {
			continue
		}
		if minExp.IsZero() || c.expires.Before(minExp) {
			minExp = c.expires
		}
		if c.expires.After(maxExp) {
			maxExp = c.expires
		}
	}
	daysUntil := func(t time.Time) int { return int(t.Sub(now).Hours() / 24) }
	switch {
	case !maxExp.IsZero() && maxExp.Before(now):
		return len(entries), "expired", daysUntil(maxExp)
	case !minExp.IsZero() && minExp.Before(now.Add(7*24*time.Hour)):
		return len(entries), "expiring_soon", daysUntil(minExp)
	case !maxExp.IsZero():
		return len(entries), "valid", daysUntil(maxExp)
	case len(entries) > 0:
		return len(entries), "session", 0
	}
	return 0, "empty", 0
}

func (s *Server) upsertCookie(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	if domain == "_" {
		domain = ""
	}

	req, ok := decodeJSON[struct {
		Content string `json:"content"`
	}](w, r)
	if !ok {
		return
	}
	content := strings.TrimSpace(req.Content)
	if content == "" {
		http.Error(w, "content is required", http.StatusBadRequest)
		return
	}
	if err := validateNetscape(content); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if domain != "" {
		if !validDomain(domain) {
			http.Error(w, "invalid domain", http.StatusBadRequest)
			return
		}
		if err := s.Cookies.Upsert(r.Context(), domain, content); err != nil {
			s.fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}

	domains, bundles := partitionCookies(content)
	if len(domains) == 0 {
		http.Error(w, "could not detect any domain in cookies content", http.StatusBadRequest)
		return
	}
	for _, d := range domains {
		if err := s.Cookies.Upsert(r.Context(), d, bundles[d]); err != nil {
			s.fail(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string][]string{"domains": domains})
}

func validateNetscape(content string) error {
	hasHeader := strings.Contains(content, "Netscape HTTP Cookie File")
	hasTabs := strings.Contains(content, "\t")
	if !hasHeader && !hasTabs {
		return errors.New("content must be in Netscape cookies format")
	}
	return nil
}

func DetectDomains(content string) []string {
	domains, _ := partitionCookies(content)
	return domains
}

func (s *Server) deleteCookie(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	if !validDomain(domain) {
		http.Error(w, "invalid domain", http.StatusBadRequest)
		return
	}
	n, err := s.Cookies.Delete(r.Context(), domain)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"deleted": n})
}

func validDomain(domain string) bool {
	if len(domain) < 3 || len(domain) > 255 {
		return false
	}
	return domainRe.MatchString(domain)
}
