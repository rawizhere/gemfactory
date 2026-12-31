package translate

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// RejectedError keeps the rejected lines for the log; subtitle text stays out of the message.
type RejectedError struct {
	Lines []string
	total int
	lang  string
}

func (e *RejectedError) Error() string {
	return fmt.Sprintf("output failed %s language validation: %d of %d lines rejected", e.lang, len(e.Lines), e.total)
}

func checkTarget(lines []string, targetLang string) error {
	lang, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(targetLang)), "-")
	var bad []string
	checked := 0
	for _, line := range lines {
		if !strings.ContainsFunc(line, unicode.IsLetter) {
			continue
		}
		checked++
		if !hasTargetScript(line, lang) {
			bad = append(bad, line)
		}
	}
	if len(lines) > 0 && (checked-len(bad))*4 >= checked {
		return nil
	}
	return &RejectedError{Lines: bad, total: checked, lang: targetLang}
}

// TextLooksTarget reports whether already-translated lines (e.g. YouTube auto-translate) are in targetLang.
func TextLooksTarget(lines []string, targetLang string) bool {
	return checkTarget(lines, targetLang) == nil
}

func hasTargetScript(body, lang string) bool {
	has := func(check func(rune) bool) bool {
		return strings.ContainsFunc(body, check)
	}
	switch lang {
	case "ru", "uk", "bg", "sr", "mk", "be":
		return has(func(r rune) bool { return unicode.Is(unicode.Cyrillic, r) })
	case "ko":
		return has(func(r rune) bool { return unicode.Is(unicode.Hangul, r) })
	case "ja":
		return has(func(r rune) bool {
			return unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Han, r)
		})
	case "zh":
		return has(func(r rune) bool { return unicode.Is(unicode.Han, r) })
	case "en", "es", "fr", "de", "it", "pt", "pl", "tr", "vi", "id", "ms", "nl", "sv", "no", "da", "fi", "cs", "ro":
		return has(func(r rune) bool { return unicode.Is(unicode.Latin, r) })
	default:
		return strings.ContainsFunc(body, unicode.IsLetter)
	}
}

// SanitizeTypography normalizes dashes, quotes and spaces, dropping zero-width chars that render as tofu boxes.
func SanitizeTypography(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\u2010', '\u2011', '\u2012', '\u2013', '\u2212', '\u00AD':
			sb.WriteByte('-')
		case '\u00A0', '\u2000', '\u2001', '\u2002', '\u2003', '\u2004', '\u2005', '\u2006', '\u2007', '\u2008', '\u2009', '\u200A', '\u202F', '\u205F', '\u3000':
			sb.WriteByte(' ')
		case '\u200B', '\u200C', '\uFEFF':
		case '\u2018', '\u2019', '\u201A', '\u201B':
			sb.WriteByte('\'')
		case '\u201C', '\u201D', '\u201E', '\u201F':
			sb.WriteByte('"')
		default:
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

var postTokenRe = regexp.MustCompile(`https?://[^\s<>()«»"]+|[#@][\p{L}\p{M}\p{N}_]+`)

// restoreTokens puts back the hashtags, mentions and links the model changed.
// It gives up when some were dropped or added, because the pairs are unknown then.
func restoreTokens(original, translated string) string {
	kept := map[string]int{}
	for _, tok := range postTokenRe.FindAllString(translated, -1) {
		kept[tok]++
	}
	var lost []string
	same := map[string]int{}
	for _, tok := range postTokenRe.FindAllString(original, -1) {
		if same[tok] < kept[tok] {
			same[tok]++
		} else {
			lost = append(lost, tok)
		}
	}
	var changed []string
	seen := map[string]int{}
	for _, tok := range postTokenRe.FindAllString(translated, -1) {
		if seen[tok]++; seen[tok] > same[tok] {
			changed = append(changed, tok)
		}
	}
	if len(lost) != len(changed) {
		return translated
	}
	for i := range lost {
		if lost[i][0] != changed[i][0] {
			return translated
		}
	}
	clear(seen)
	next := 0
	return postTokenRe.ReplaceAllStringFunc(translated, func(tok string) string {
		if seen[tok]++; seen[tok] <= same[tok] {
			return tok
		}
		next++
		return lost[next-1]
	})
}

func preserveSpeakerTags(original, translated []string) []string {
	for i, tr := range translated {
		tag := strings.TrimSpace(speakerTagRe.FindString(original[i]))
		speech := original[i][len(speakerTagRe.FindString(original[i])):]
		// "Host: Hi" may come back as "Ведущий: Привет"; a label the speech itself starts with stays.
		if strings.HasSuffix(tag, ":") && !strings.HasPrefix(tr, tag) && !labelRe.MatchString(speech) {
			tr = labelRe.ReplaceAllString(tr, "")
		}
		if tag != "" && !strings.HasPrefix(tr, tag) && !strings.HasPrefix(tr, "[") && !strings.HasPrefix(tr, "(") {
			translated[i] = tag + " " + tr
		}
	}
	return translated
}

var labelRe = regexp.MustCompile(`^[\p{L}\p{N}_]*\p{L}[\p{L}\p{N}_]*:\s+`)

var speakerTagRe = regexp.MustCompile(`^(\[[^\]]+\]|\([^\)]+\)|[0-9]*[A-Za-z_가-힣][A-Za-z0-9_가-힣]*:)\s*`)
