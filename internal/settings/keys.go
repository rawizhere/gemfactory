package settings

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"gemfactory/internal/config"
)

type Key struct {
	Name     string
	Def      string
	Masked   bool // secret value, shown masked
	Range    *Range
	Options  []string
	Validate func(string) error

	normalize func(string) string
}

// Range is an inclusive integer range.
type Range struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

// Check trims and validates v; an empty value clears the stored one and is always accepted.
func (k Key) Check(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	if r := k.Range; r != nil {
		if n, err := strconv.Atoi(v); err != nil || n < r.Min || n > r.Max {
			return "", fmt.Errorf("must be an integer between %d and %d", r.Min, r.Max)
		}
	}
	if k.Options != nil && !slices.Contains(k.Options, v) {
		return "", fmt.Errorf("must be one of: %s", strings.Join(k.Options, ", "))
	}
	if k.Validate != nil {
		if err := k.Validate(v); err != nil {
			return "", err
		}
	}
	return v, nil
}

func (k Key) accept(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if k.normalize != nil {
		v = k.normalize(v)
	}
	v, err := k.Check(v)
	return v, err == nil && v != ""
}

func intKey(name string, def, min, max int) Key {
	return Key{Name: name, Def: strconv.Itoa(def), Range: &Range{Min: min, Max: max}}
}

func boolKey(name string, def bool) Key {
	return Key{Name: name, Def: strconv.FormatBool(def), Options: []string{"false", "true"}, normalize: normalizeBool}
}

func normalizeBool(v string) string {
	switch strings.ToLower(v) {
	case "1", "true", "yes", "on":
		return "true"
	case "0", "false", "no", "off":
		return "false"
	default:
		return v
	}
}

func secondsKey(name string, def, min, max int) Key {
	k := intKey(name, def, min, max)
	k.normalize = func(v string) string {
		if d, err := time.ParseDuration(v); err == nil {
			return strconv.Itoa(int(d.Seconds()))
		}
		return v
	}
	return k
}

// Web-editable keys, in the order the settings panel lists them.
var (
	DownloadConcurrency      = intKey("DOWNLOAD_CONCURRENCY", 4, 1, 20)
	DownloadRetentionHours   = intKey("DOWNLOAD_RETENTION_HOURS", 24, 1, 8760)
	TGFileLimitMB            = intKey("TG_FILE_LIMIT_MB", 49, 1, 2048)
	ClipMaxDurationSeconds   = intKey("CLIP_MAX_DURATION_SECONDS", 300, 5, 3600)
	ClipMaxDurationHQSeconds = intKey("CLIP_MAX_DURATION_HQ_SECONDS", 30, 5, 600)
	ClipMaxIntervals         = intKey("CLIP_MAX_INTERVALS", 5, 1, 50)
	YTDLPProxy               = Key{Name: "YTDLP_PROXY", Masked: true}
	YTDLPCDNStrategy         = Key{Name: "YTDLP_CDN_STRATEGY", Def: "fallback_first", Options: []string{"fallback_first", "primary_first", "off"}}
	YTDLPSocketTimeout       = intKey("YTDLP_SOCKET_TIMEOUT", 10, 3, 60)
	YTDLPRetries             = intKey("YTDLP_RETRIES", 1, 0, 10)
	ClipCRF                  = intKey("CLIP_CRF", 20, 15, 35)
	SubsCRF                  = intKey("SUBS_CRF", 20, 15, 35)
	ClipPreset               = Key{Name: "CLIP_PRESET", Def: "fast", Options: []string{"ultrafast", "superfast", "veryfast", "faster", "fast", "medium", "slow"}}
	ClipAudioBitrate         = Key{Name: "CLIP_AUDIO_BITRATE", Def: "192k", Options: []string{"128k", "192k", "256k", "320k"}}
	ClipDeleteStatus         = boolKey("CLIP_DELETE_STATUS", false)
	TranslationTimeout       = secondsKey("TRANSLATION_TIMEOUT", 180, 10, 600)
	SubsYouTubeOnly          = boolKey("SUBS_YOUTUBE_ONLY", false)
	SubsSourcePrefRU         = Key{Name: "SUBS_SOURCE_PREF_RU", Def: "en,ko"}
	TranslationPrompt        = Key{Name: "TRANSLATION_PROMPT", Def: defaultTranslationPrompt}
	PostTranslationPrompt    = Key{Name: "POST_TRANSLATION_PROMPT", Def: defaultPostTranslationPrompt}
	GeminiAPIKey             = Key{Name: "GEMINI_API_KEY", Masked: true}
	GeminiModel              = Key{Name: "GEMINI_MODEL", Def: "gemini-3.5-flash-lite"}
	GeminiThinking           = Key{Name: "GEMINI_THINKING", Def: "default", Options: []string{"default", "minimal", "budget0"}}
	GrokEnabled              = boolKey("GROK_ENABLED", true)
	GrokRateLimit            = intKey("GROK_RATE_LIMIT", 3, 1, 1000) // requests per user per minute
	GrokMaxChars             = intKey("GROK_MAX_CHARS", 3000, 100, 50000)
	GrokPrompt               = Key{Name: "GROK_PROMPT", Def: defaultGrokPrompt}
	GrokRetellPrompt         = Key{Name: "GROK_RETELL_PROMPT", Def: defaultGrokRetellPrompt}
	GrokOpinionPrompt        = Key{Name: "GROK_OPINION_PROMPT", Def: defaultGrokOpinionPrompt}
	ScraperUserAgents        = Key{Name: "SCRAPER_USER_AGENTS", Def: strings.Join(config.DefaultScraperUserAgents, "\n"), Validate: validateUserAgents}
	WidgetClipEnabled        = boolKey("WIDGET_CLIP_ENABLED", false)
	WidgetProgressEnabled    = boolKey("WIDGET_PROGRESS_ENABLED", false)
	WidgetReleasesEnabled    = boolKey("WIDGET_RELEASES_ENABLED", false)
)

// Keys read through the Provider but not edited in the settings panel.
var (
	BotToken       = Key{Name: "BOT_TOKEN"}
	AdminChatID    = Key{Name: "ADMIN_CHAT_ID"}    // learned from the admin's first private message
	AdminChatOwner = Key{Name: "ADMIN_CHAT_OWNER"} // ADMIN_USERNAME for which ADMIN_CHAT_ID was learned
)

// Editable lists the keys managed by the web settings panel, in display order.
var Editable = []Key{
	DownloadConcurrency, DownloadRetentionHours, TGFileLimitMB, ClipMaxDurationSeconds, ClipMaxDurationHQSeconds, ClipMaxIntervals,
	YTDLPProxy, YTDLPCDNStrategy, YTDLPSocketTimeout, YTDLPRetries, ClipCRF, SubsCRF, ClipPreset, ClipAudioBitrate, ClipDeleteStatus,
	TranslationTimeout, SubsYouTubeOnly, SubsSourcePrefRU, TranslationPrompt, PostTranslationPrompt, GeminiAPIKey, GeminiModel, GeminiThinking,
	GrokEnabled, GrokRateLimit, GrokMaxChars, GrokPrompt, GrokRetellPrompt, GrokOpinionPrompt,
	ScraperUserAgents,
	WidgetClipEnabled, WidgetProgressEnabled, WidgetReleasesEnabled,
}

// Lookup returns the editable key with the given name.
func Lookup(name string) (Key, bool) {
	i := slices.IndexFunc(Editable, func(k Key) bool { return k.Name == name })
	if i < 0 {
		return Key{}, false
	}
	return Editable[i], true
}

// validateUserAgents requires a non-comment line, matching what scraper.ParseUserAgents accepts.
func validateUserAgents(v string) error {
	for _, line := range strings.Split(v, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			return nil
		}
	}
	return fmt.Errorf("add at least one user agent line")
}
