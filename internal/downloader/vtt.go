package downloader

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"

	"gemfactory/internal/translate"
)

// vttTagReplacer strips YouTube auto-caption styling tags.
var vttTagReplacer = strings.NewReplacer("<c>", "", "</c>", "")

// inlineWordTimestampRe matches inline word-timing tags such as <00:00:00.546> found in YouTube auto-generated subtitle payloads.
var inlineWordTimestampRe = regexp.MustCompile(`<\d{2}:\d{2}:\d{2}\.\d{3}>`)

// vttEscaper keeps "<" and "-->" in caption text from being read as tags or timings.
var vttEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func json3ToVTT(data []byte) ([]byte, error) {
	var payload struct {
		Events []struct {
			TStartMs    float64 `json:"tStartMs"`
			DDurationMs float64 `json:"dDurationMs"`
			Segs        []struct {
				UTF8 string `json:"utf8"`
			} `json:"segs"`
		} `json:"events"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("parse json3 captions: %w", err)
	}
	if len(payload.Events) == 0 {
		return nil, fmt.Errorf("json3 captions contain no events")
	}

	var cues []vttCue
	for _, ev := range payload.Events {
		var text strings.Builder
		for _, seg := range ev.Segs {
			text.WriteString(seg.UTF8)
		}
		line := strings.TrimRight(text.String(), "\n")
		if strings.TrimSpace(line) == "" {
			continue
		}
		cues = append(cues, vttCue{start: ev.TStartMs, end: ev.TStartMs + ev.DDurationMs, lines: []string{vttEscaper.Replace(line)}})
	}
	return writeVTT(cues, "en"), nil
}

func vttTextLines(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, c := range parseVTT(data) {
		out = append(out, c.lines...)
	}
	return out
}

func splitDialogueLines(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "- ") {
			lines[i] = strings.ReplaceAll(l, " - ", "\n- ")
		}
	}
	return strings.Join(lines, "\n")
}

type vttCue struct {
	start, end float64
	lines      []string
}

// parseVTT reads WebVTT cues, tolerating YouTube quirks: CRLF, cue settings after the timing,
// numeric cue ids, styling/inline word-timing tags and whitespace-only filler lines.
func parseVTT(data []byte) []vttCue {
	var cues []vttCue
	var cur *vttCue
	var noStart, noEnd []bool
	var curNoStart, curNoEnd bool
	flush := func() {
		if cur != nil && len(cur.lines) > 0 {
			cues = append(cues, *cur)
			noStart, noEnd = append(noStart, curNoStart), append(noEnd, curNoEnd)
		}
		cur = nil
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if l, r, ok := strings.Cut(line, "-->"); ok {
			flush()
			start, err1 := parseCueTime(l)
			end, err2 := parseCueTime(r)
			cur, curNoStart, curNoEnd = &vttCue{start: start, end: end}, err1 != nil, err2 != nil
			continue
		}
		if cur == nil {
			continue
		}
		if line == "" {
			flush()
			continue
		}
		line = translate.SanitizeTypography(inlineWordTimestampRe.ReplaceAllString(vttTagReplacer.Replace(line), ""))
		if strings.TrimSpace(line) == "" {
			continue
		}
		cur.lines = append(cur.lines, line)
	}
	flush()
	for i := range cues {
		if noStart[i] {
			cues[i].start = 0
			if i > 0 {
				cues[i].start = cues[i-1].end
			}
		}
		if noEnd[i] {
			cues[i].end = cues[i].start + defaultCueMs
			if i+1 < len(cues) && !noStart[i+1] && cues[i+1].start > cues[i].start {
				cues[i].end = cues[i+1].start
			}
		}
		if (noStart[i] || noEnd[i]) && cues[i].end <= cues[i].start {
			cues[i].end = cues[i].start + defaultCueMs
		}
	}
	return cues
}

const defaultCueMs = 2000

func parseCueTime(s string) (float64, error) {
	f := strings.Fields(s)
	if len(f) == 0 {
		return 0, fmt.Errorf("missing cue time")
	}
	return ParseTimecode(strings.ReplaceAll(f[0], ",", "."))
}

func writeVTT(cues []vttCue, lang string) []byte {
	var b strings.Builder
	b.WriteString("WEBVTT\nKind: captions\nLanguage: " + lang + "\n\n")
	for _, c := range cues {
		b.WriteString(FormatTimecode(c.start) + " --> " + FormatTimecode(c.end) + "\n")
		// A blank line ends a cue, so one inside the text would cut off the rest.
		for _, line := range strings.Split(strings.Join(c.lines, "\n"), "\n") {
			if strings.TrimSpace(line) != "" {
				b.WriteString(line + "\n")
			}
		}
		b.WriteString("\n")
	}
	return []byte(b.String())
}

// TrimVTTFile keeps cues overlapping [startMs, endMs), shifts their timestamps relative to startMs and writes the result to outPath. Returns the number of cues kept.
func TrimVTTFile(inPath string, startMs, endMs float64, outPath string) (int, error) {
	data, err := os.ReadFile(inPath)
	if err != nil {
		return 0, fmt.Errorf("read subtitles: %w", err)
	}
	var kept []vttCue
	for _, c := range parseVTT(data) {
		if c.start >= endMs || c.end <= startMs {
			continue
		}
		c.start, c.end = max(c.start-startMs, 0), c.end-startMs
		kept = append(kept, c)
	}
	if err := os.WriteFile(outPath, writeVTT(kept, "en"), 0644); err != nil {
		return 0, fmt.Errorf("write trimmed subtitles: %w", err)
	}
	return len(kept), nil
}
