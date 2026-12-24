package downloader

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/text/language"
)

// timecodePattern matches "SS(.ms)", "MM:SS(.ms)" and "HH:MM:SS(.ms)" tokens.
var timecodePattern = regexp.MustCompile(`\b(?:\d{1,2}:)?(?:\d{1,2}:)?\d+(?:\.\d+)?\b`)

// IsValidLangTag reports whether s is a well-formed BCP-47 language tag.
func IsValidLangTag(s string) bool {
	tag, err := language.Parse(s)
	return err == nil && !tag.IsRoot()
}

// ClipRequest describes a single clip job.
type ClipRequest struct {
	URL       string
	Start     string
	End       string
	SubsLang  string // empty = no subs
	SubsNoLLM bool   // translate via YouTube auto-translate only
	Quality   string // e.g. "720p", "720", "1080p"
	HQ        bool   // up to 2K
	GIF       bool   // drop audio track
	Shorts    bool   // download whole short, best quality
	AudioOnly bool   // extract mp3
	NoDesc    bool   // send the result without a caption

	CaptionLang string // translate the post caption into this language; empty = original
}

// Full reports whether the request is for the whole video.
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

// Mode is what a clip command makes from the video.
type Mode int

const (
	ModeClip Mode = iota
	ModeGIF
	ModeSubs
	ModeAudio
)

// ParseRequests parses command arguments (URL, flags, optional language tag, timecode pairs) into one request per interval.
func ParseRequests(args []string, mode Mode) ([]ClipRequest, error) {
	// /mp3 without timecodes means the full track.
	reqs, err := parseArgs(args, mode == ModeAudio)
	for i := range reqs {
		reqs[i].setMode(mode)
	}
	return reqs, err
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

// setFlag applies a one-word command flag; false means arg is not a flag.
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
	case "meta":
		// Accepted and ignored: old messages still carry this flag.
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

var (
	youtubeIDPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?:youtube\.com/(?:watch\?(?:.*&)?v=|embed/|shorts/|live/))([A-Za-z0-9_-]{11})`),
		regexp.MustCompile(`youtu\.be/([A-Za-z0-9_-]{11})`),
	}
	tiktokIDPatterns = []*regexp.Regexp{
		regexp.MustCompile(`tiktok\.com/@[\w.-]+/video/(\d+)`),
		regexp.MustCompile(`(?:vm|vt)\.tiktok\.com/([A-Za-z0-9_-]+)`),
		regexp.MustCompile(`tiktok\.com/t/([A-Za-z0-9_-]+)`),
		regexp.MustCompile(`tiktok\.com/v/(\d+)`),
	}
	instagramPostRe = regexp.MustCompile(`instagram\.com/(?:[\w.]+/)?(?:p|reels?|tv)/([A-Za-z0-9_-]+)`)
	twitterPostRe   = regexp.MustCompile(`(?:^|[/.])(?:twitter|x)\.com/[^/?#]+(?:/web)?/status(?:es)?/(\d+)`)
)

func videoIDFromURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		raw = u.String()
	}
	for _, re := range youtubeIDPatterns {
		if m := re.FindStringSubmatch(raw); len(m) > 1 {
			return m[1], nil
		}
	}
	if id := instagramShortcode(raw); id != "" {
		return "ig_" + id, nil
	}
	if id := tweetID(raw); id != "" {
		return "tw_" + id, nil
	}
	for _, re := range tiktokIDPatterns {
		if m := re.FindStringSubmatch(raw); len(m) > 1 {
			return "tt_" + m[1], nil
		}
	}
	if matched, _ := regexp.MatchString(`^[A-Za-z0-9_-]{11}$`, raw); matched {
		return raw, nil
	}
	return "", fmt.Errorf("cannot extract video id from %q", raw)
}

func IsTikTokURL(raw string) bool {
	return strings.Contains(raw, "tiktok.com")
}

func IsShortsURL(raw string) bool {
	return strings.Contains(raw, "/shorts/")
}

func instagramShortcode(raw string) string {
	if m := instagramPostRe.FindStringSubmatch(raw); len(m) > 1 {
		return m[1]
	}
	return ""
}

func tweetID(raw string) string {
	if m := twitterPostRe.FindStringSubmatch(raw); len(m) > 1 {
		return m[1]
	}
	return ""
}

// captionLang returns "ru" or "en", the languages tweets are translated into, or "" for anything else.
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
	return strings.Contains(raw, "youtube.com/") || strings.Contains(raw, "youtu.be/")
}

// parenLinkPattern matches parenthesized fragments containing a link, e.g. "(https://youtu.be/x?t=12)".
var parenLinkPattern = regexp.MustCompile(`\([^()]*https?://[^()]*\)`)

// DetectImplicitClips parses a command-less message with YouTube URLs and intervals; nil for commands or URLs without a valid interval.
func DetectImplicitClips(text string) []ClipRequest {
	text = strings.TrimSpace(text)
	if text == "" || strings.HasPrefix(text, "/") {
		return nil
	}
	fields := strings.Fields(parenLinkPattern.ReplaceAllString(text, " "))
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
