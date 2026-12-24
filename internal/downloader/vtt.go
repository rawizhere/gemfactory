package downloader

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"gemfactory/internal/translate"
)

// vttTagReplacer strips YouTube auto-caption styling tags.
var vttTagReplacer = strings.NewReplacer("<c>", "", "</c>", "")

// inlineWordTimestampRe matches inline word-timing tags such as <00:00:00.546> found in YouTube auto-generated subtitle payloads.
var inlineWordTimestampRe = regexp.MustCompile(`<\d{2}:\d{2}:\d{2}\.\d{3}>`)

// json3ToVTT converts a YouTube json3 caption payload into a WebVTT document.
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
		cues = append(cues, vttCue{start: ev.TStartMs, end: ev.TStartMs + ev.DDurationMs, lines: []string{line}})
	}
	return writeVTT(cues, "en"), nil
}

// vttTextLines returns the cue text lines of a VTT file, skipping the header and timestamps.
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

// splitDialogueLines puts each speaker of an inline "- A. - B." exchange on its own line.
func splitDialogueLines(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "- ") {
			lines[i] = strings.ReplaceAll(l, " - ", "\n- ")
		}
	}
	return strings.Join(lines, "\n")
}

// vttCue is one subtitle cue: timing in ms plus its text lines.
type vttCue struct {
	start, end float64
	lines      []string
}

// parseVTT reads WebVTT cues, tolerating YouTube quirks: CRLF, cue settings after the timing,
// numeric cue ids, styling/inline word-timing tags and whitespace-only filler lines.
// Cues with an unparsable timing or no text are dropped.
func parseVTT(data []byte) []vttCue {
	var cues []vttCue
	var cur *vttCue
	// A malformed timing line keeps its cue; the missing time is filled from the neighbours below.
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
		// Drop whitespace-only filler lines and numeric cue ids that leaked into the text.
		if strings.TrimSpace(line) == "" || len(cur.lines) == 0 && isNumericLine(line) {
			continue
		}
		cur.lines = append(cur.lines, line)
	}
	flush()
	// Missing start = previous cue's end; missing end = next cue's start, or start + defaultCueMs.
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

// defaultCueMs is the display time given to a cue whose end cannot be recovered.
const defaultCueMs = 2000

// parseCueTime reads the timestamp at the start of one side of a timing line ("00:00:01.000 align:start"), accepting SRT-style commas.
func parseCueTime(s string) (float64, error) {
	f := strings.Fields(s)
	if len(f) == 0 {
		return 0, fmt.Errorf("missing cue time")
	}
	return ParseTimecode(strings.ReplaceAll(f[0], ",", "."))
}

// writeVTT renders cues as a WebVTT document with the canonical header.
func writeVTT(cues []vttCue, lang string) []byte {
	var b strings.Builder
	b.WriteString("WEBVTT\nKind: captions\nLanguage: " + lang + "\n\n")
	for _, c := range cues {
		b.WriteString(FormatTimecode(c.start) + " --> " + FormatTimecode(c.end) + "\n")
		b.WriteString(strings.Join(c.lines, "\n") + "\n\n")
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
		if c.start >= endMs {
			break
		}
		if c.end <= startMs {
			continue
		}
		c.start, c.end = max(c.start-startMs, 0), c.end-startMs
		kept = append(kept, c)
	}
	kept = dedupeRollingCues(kept)
	if err := os.WriteFile(outPath, writeVTT(kept, "en"), 0644); err != nil {
		return 0, fmt.Errorf("write trimmed subtitles: %w", err)
	}
	return len(kept), nil
}

// dedupeRollingCues collapses the echo repeats YouTube auto-captions carry from cue to cue.
func dedupeRollingCues(cues []vttCue) []vttCue {
	var prevLower []string
	out := make([]vttCue, 0, len(cues))
	for _, c := range cues {
		raw := strings.Join(c.lines, " ")
		words := strings.Fields(raw)
		lower := make([]string, len(words))
		for i, w := range words {
			lower[i] = strings.ToLower(w)
		}
		skip := longestWordOverlap(prevLower, lower)
		if skip >= len(words) {
			continue
		}
		prevLower = lower
		c.lines = []string{strings.Join(words[skip:], " ")}
		out = append(out, c)
	}
	return out
}

func longestWordOverlap(a, b []string) int {
	max := len(a)
	if len(b) < max {
		max = len(b)
	}
	for n := max; n > 0; n-- {
		match := true
		for i := 0; i < n; i++ {
			if a[len(a)-n+i] != b[i] {
				match = false
				break
			}
		}
		if match {
			return n
		}
	}
	return 0
}

func isNumericLine(s string) bool {
	_, err := strconv.Atoi(strings.TrimSpace(s))
	return err == nil
}
