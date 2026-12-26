package downloader

import (
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/text/language"
)

// timecodePattern matches "SS(.ms)", "MM:SS(.ms)" and "HH:MM:SS(.ms)" tokens.
var timecodePattern = regexp.MustCompile(`\b(?:\d{1,2}:)?(?:\d{1,2}:)?\d+(?:\.\d+)?\b`)

// IsValidLangTag reports whether s is a supported subtitle language.
func IsValidLangTag(s string) bool {
	base, _, _ := strings.Cut(strings.ToLower(s), "-")
	switch base {
	case "en", "ru", "uk", "bg", "ko", "ja", "zh", "es", "pt", "id", "de", "fr", "it", "nl", "pl", "cs", "sk", "sv", "da", "fi", "tr", "vi", "ro", "hu", "ar", "he", "hi", "th", "el", "fa", "ms", "tl", "fil", "ca", "nb", "no":
	default:
		return false
	}
	tag, err := language.Parse(s)
	return err == nil && !tag.IsRoot()
}

type ClipRequest struct {
	URL       string
	Start     string
	End       string
	SubsLang  string
	SubsNoLLM bool
	Quality   string
	HQ        bool
	GIF       bool
	Shorts    bool
	AudioOnly bool
	NoDesc    bool

	CaptionLang string
}

func (r ClipRequest) Full() bool { return r.Start == "" && r.End == "" }

// Bounds returns the interval in ms, 0-0 for the whole video.
func (r ClipRequest) Bounds() (startMs, endMs float64, err error) {
	if r.Full() {
		return 0, 0, nil
	}
	if startMs, err = ParseTimecode(r.Start); err != nil {
		return 0, 0, fmt.Errorf("invalid start: %w", err)
	}
	if endMs, err = ParseTimecode(r.End); err != nil {
		return 0, 0, fmt.Errorf("invalid end: %w", err)
	}
	if endMs <= startMs {
		return 0, 0, fmt.Errorf("end %s must be after start %s", r.End, r.Start)
	}
	return startMs, endMs, nil
}

type Mode int

const (
	ModeClip Mode = iota
	ModeGIF
	ModeSubs
	ModeAudio
)

// ParseRequests parses command arguments (URL, flags, optional language tag, timecode pairs) into one request per interval.
func ParseRequests(args []string, mode Mode) ([]ClipRequest, error) {
	reqs, err := parseArgs(args, mode == ModeAudio)
	for i := range reqs {
		reqs[i].setMode(mode)
		if err := reqs[i].validateMode(); err != nil {
			return nil, err
		}
	}
	return reqs, err
}

func (r ClipRequest) validateMode() error {
	if r.Full() && (r.GIF || r.SubsLang != "") {
		return fmt.Errorf("GIF and subtitle requests require start and end times")
	}
	if r.SubsLang != "" && !IsValidLangTag(r.SubsLang) {
		return fmt.Errorf("unsupported subtitle language")
	}
	return nil
}

func (r *ClipRequest) setMode(mode Mode) {
	r.GIF = mode == ModeGIF
	r.AudioOnly = mode == ModeAudio
	switch {
	case mode != ModeSubs:
		r.SubsLang, r.SubsNoLLM = "", false
	case r.SubsLang == "":
		r.SubsLang = "en"
	}
}

func (r *ClipRequest) setFlag(arg string) bool {
	switch arg {
	case "720p", "-720p", "720", "-720":
		r.Quality = "720p"
	case "hq":
		r.HQ = true
	case "nollm":
		r.SubsNoLLM = true
	case "nodesc":
		r.NoDesc = true

	default:
		return false
	}
	return true
}

func parseArgs(args []string, allowFull bool) ([]ClipRequest, error) {
	var req ClipRequest
	var rest []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case strings.HasPrefix(arg, "http://") || strings.HasPrefix(arg, "https://"):
			if req.URL == "" {
				req.URL = arg
			}
		case strings.Contains(arg, "http"):
			// Other URL-like tokens (link previews, "--opt=http...") never reach yt-dlp.
		case arg == "-q" || arg == "-quality":
			if i+1 < len(args) {
				next := strings.TrimSpace(args[i+1])
				if next == "720" || next == "720p" || next == "1080" || next == "1080p" {
					req.Quality = next
					i++
					continue
				}
			}
			rest = append(rest, arg)
		case req.setFlag(arg):
		case req.SubsLang == "" && IsValidLangTag(arg):
			req.SubsLang = arg
		default:
			rest = append(rest, arg)
		}
	}

	if req.URL == "" {
		return nil, fmt.Errorf("no video URL found")
	}

	if _, err := ParseMediaURL(req.URL); err != nil {
		return nil, err
	}
	matches := timecodePattern.FindAllString(strings.Join(rest, " "), -1)
	// Shorts, posts and TikTok videos do not require timecodes (download whole video).
	if whole := IsDirectDownloadURL(req.URL); len(matches) == 0 && (whole || allowFull) {
		req.Shorts = whole
		return []ClipRequest{req}, nil
	}

	if len(matches) == 0 || len(matches)%2 != 0 {
		return nil, fmt.Errorf("no time intervals found; provide start/end pairs, e.g. 0:26 0:32")
	}

	var reqs []ClipRequest
	for pair := range slices.Chunk(matches, 2) {
		req.Start, req.End = pair[0], pair[1]
		if _, _, err := req.Bounds(); err != nil {
			return nil, err
		}
		reqs = append(reqs, req)
	}
	return reqs, nil
}

func ParseTimecode(s string) (float64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty timecode")
	}

	parts := strings.Split(s, ":")
	if len(parts) > 3 {
		return 0, fmt.Errorf("invalid timecode %q", s)
	}

	values := make([]float64, len(parts))
	for i, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			return 0, fmt.Errorf("invalid timecode %q: empty component", s)
		}
		v, err := strconv.ParseFloat(p, 64)
		if err != nil || v < 0 {
			return 0, fmt.Errorf("invalid timecode component %q in %q", p, s)
		}
		values[i] = v
	}

	var ms float64
	switch len(values) {
	case 1: // seconds (possibly fractional)
		ms = values[0] * 1000
	case 2: // MM:SS(.mmm)
		ms = values[0]*60*1000 + values[1]*1000
	default: // HH:MM:SS(.mmm)
		ms = values[0]*3600*1000 + values[1]*60*1000 + values[2]*1000
	}

	if math.IsNaN(ms) || math.IsInf(ms, 0) || ms >= math.MaxInt64 {
		return 0, fmt.Errorf("timecode out of range")
	}
	return ms, nil
}

func FormatTimecode(ms float64) string {
	total := int64(ms)
	h := total / (1000 * 60 * 60)
	m := (total % (1000 * 60 * 60)) / (1000 * 60)
	s := (total % (1000 * 60)) / 1000
	millis := total % 1000
	return fmt.Sprintf("%02d:%02d:%02d.%03d", h, m, s, millis)
}

type MediaSource struct {
	Platform, ID, CanonicalURL, CookieDomain string
}

var (
	youtubeID       = regexp.MustCompile("^[A-Za-z0-9_-]{11}$")
	tiktokPath      = regexp.MustCompile("^/(?:@[A-Za-z0-9_.-]+/video/([0-9]+)|v/([0-9]+)|t/([A-Za-z0-9_-]+))$")
	tiktokShort     = regexp.MustCompile("^/[A-Za-z0-9_-]+$")
	instagramPostRe = regexp.MustCompile("^/(?:[A-Za-z0-9_.]+/)?(p|reels?|tv)/([A-Za-z0-9_-]+)$")
	twitterPostRe   = regexp.MustCompile("^/[A-Za-z0-9_]+(?:/web)?/status(?:es)?/([0-9]+)(?:/(?:photo|video)/[0-9]+)?$")
)

func ParseMediaURL(raw string) (MediaSource, error) {
	raw = strings.TrimSpace(raw)
	invalid := fmt.Errorf("cannot extract video id from unsupported URL")
	if youtubeID.MatchString(raw) {
		raw = "https://youtu.be/" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || u.RawPath != "" {
		return MediaSource{}, invalid
	}
	host := strings.ToLower(u.Host)
	path := strings.TrimSuffix(u.Path, "/")
	switch host {
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com", "youtu.be":
		var id string
		short := false
		switch {
		case host == "youtu.be":
			id = strings.TrimPrefix(path, "/")
		case path == "/watch":
			id = u.Query().Get("v")
		default:
			kind, value, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
			if kind == "embed" || kind == "live" || kind == "shorts" {
				id = value
				short = kind == "shorts"
			}
		}
		if youtubeID.MatchString(id) {
			canonical := "https://www.youtube.com/watch?v=" + id
			if short {
				canonical = "https://www.youtube.com/shorts/" + id
			}
			return MediaSource{"youtube", id, canonical, "youtube.com"}, nil
		}
	case "www.tiktok.com", "tiktok.com":
		if m := tiktokPath.FindStringSubmatch(path); m != nil {
			return MediaSource{"tiktok", "tt_" + strings.Join(m[1:], ""), "https://www.tiktok.com" + path, "tiktok.com"}, nil
		}
	case "vm.tiktok.com", "vt.tiktok.com":
		if tiktokShort.MatchString(path) {
			return MediaSource{"tiktok", "tt_" + path[1:], "https://" + host + path + "/", "tiktok.com"}, nil
		}
	case "instagram.com", "www.instagram.com":
		if m := instagramPostRe.FindStringSubmatch(path); m != nil {
			return MediaSource{"instagram", "ig_" + m[2], "https://www.instagram.com/" + m[1] + "/" + m[2] + "/", "instagram.com"}, nil
		}
	case "twitter.com", "mobile.twitter.com", "x.com", "mobile.x.com":
		if m := twitterPostRe.FindStringSubmatch(path); m != nil {
			return MediaSource{"x", "tw_" + m[1], "https://x.com/i/status/" + m[1], "x.com"}, nil
		}
	}
	return MediaSource{}, invalid
}

func videoIDFromURL(raw string) (string, error) { src, err := ParseMediaURL(raw); return src.ID, err }
func IsTikTokURL(raw string) bool               { src, _ := ParseMediaURL(raw); return src.Platform == "tiktok" }
func IsShortsURL(raw string) bool {
	src, _ := ParseMediaURL(raw)
	return src.Platform == "youtube" && strings.Contains(src.CanonicalURL, "/shorts/")
}
func instagramShortcode(raw string) string {
	src, _ := ParseMediaURL(raw)
	if src.Platform == "instagram" {
		return src.ID[3:]
	}
	return ""
}
func tweetID(raw string) string {
	src, _ := ParseMediaURL(raw)
	if src.Platform == "x" {
		return src.ID[3:]
	}
	return ""
}

func captionLang(raw, lang string) string {
	lang = strings.ToLower(lang)
	if tweetID(raw) == "" || lang != "ru" && lang != "en" {
		return ""
	}
	return lang
}

// IsPostURL reports whether raw is an Instagram post/reel or an X status: a post that may hold photos and videos.
func IsPostURL(raw string) bool {
	return instagramShortcode(raw) != "" || tweetID(raw) != ""
}

func IsDirectDownloadURL(raw string) bool {
	return IsTikTokURL(raw) || IsShortsURL(raw) || IsPostURL(raw)
}

// IsYouTubeURL reports whether raw points to youtube.com or youtu.be.
func IsYouTubeURL(raw string) bool {
	src, _ := ParseMediaURL(raw)
	return src.Platform == "youtube" && !youtubeID.MatchString(raw)
}

// parenLinkPattern matches parenthesized fragments containing a link, e.g. "(https://youtu.be/x?t=12)".
var parenLinkPattern = regexp.MustCompile(`\([^()]*https?://[^()]*\)`)

// DetectImplicitClips parses a command-less message with YouTube URLs and intervals; nil for commands or URLs without a valid interval.
func DetectImplicitClips(text string) []ClipRequest {
	text = strings.TrimSpace(text)
	if text == "" || strings.HasPrefix(text, "/") {
		return nil
	}
	fields := slices.DeleteFunc(strings.Fields(parenLinkPattern.ReplaceAllString(text, " ")), func(f string) bool {
		return strings.EqualFold(f, "no") || strings.EqualFold(f, "id")
	})
	var reqs []ClipRequest
	lang := ""
	for i := 0; i < len(fields); {
		if !IsYouTubeURL(fields[i]) {
			i++
			continue
		}
		j := i + 1
		for j < len(fields) && !IsYouTubeURL(fields[j]) {
			j++
		}
		part, err := parseArgs(fields[i:j], false)
		if err != nil || part[0].Shorts {
			return nil
		}
		if part[0].SubsLang != "" {
			lang = part[0].SubsLang
		}
		reqs = append(reqs, part...)
		i = j
	}
	// A trailing lang tag applies to every job in the message.
	mode := ModeClip
	if lang != "" {
		mode = ModeSubs
	}
	for i := range reqs {
		reqs[i].SubsLang = lang
		reqs[i].setMode(mode)
		if err := reqs[i].validateMode(); err != nil {
			return nil
		}
	}
	return reqs
}

// DirectRequest is the request for a bare link; its only flags are hq and nodesc, and a single other word after the link is the caption language.
func DirectRequest(rawURL, text string) ClipRequest {
	req := ClipRequest{URL: rawURL, Shorts: true}
	lang, words, seenURL := "", 0, false
	for _, arg := range strings.Fields(text) {
		switch {
		case strings.Contains(arg, "http"):
			seenURL = true
		case arg == "hq":
			req.HQ = true
		case arg == "nodesc":
			req.NoDesc = true
		default:
			words++
			if seenURL {
				lang = arg
			}
		}
	}
	if words == 1 && !req.NoDesc {
		req.CaptionLang = captionLang(rawURL, lang)
	}
	return req
}

func ExtractFirstURL(text string) string {
	for _, field := range strings.Fields(text) {
		if strings.HasPrefix(field, "http://") || strings.HasPrefix(field, "https://") {
			return strings.TrimRight(field, ".,)!?]>")
		}
	}
	return ""
}
