package translate

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPreserveSpeakerTags(t *testing.T) {
	orig := []string{
		"[SUI] Pop off pop off",
		"(CHORUS) Yeah we fly high",
		"Regular line without speaker tag",
		"[수이] 안녕하세요",
		"KiiiKiii: Let's dance",
	}

	trans := []string{
		"Pop off, pop off",
		"Yeah, we are flying high",
		"Regular line without speaker",
		"Hello",
		"Let's dance",
	}

	got := preserveSpeakerTags(orig, trans)

	require.Equal(t, "[SUI] Pop off, pop off", got[0], "expected [SUI] preserved")
	require.Equal(t, "(CHORUS) Yeah, we are flying high", got[1], "expected (CHORUS) preserved")
	require.Equal(t, "Regular line without speaker", got[2], "expected no tag added")
	require.Equal(t, "[수이] Hello", got[3], "expected [수이] preserved")
	require.Equal(t, "KiiiKiii: Let's dance", got[4], "expected KiiiKiii: preserved")

	// If translation already preserved it, don't duplicate
	alreadyPreserved := []string{"[SUI] Pop off, pop off"}
	origSingle := []string{"[SUI] Pop off"}
	gotSingle := preserveSpeakerTags(origSingle, alreadyPreserved)
	require.Equal(t, "[SUI] Pop off, pop off", gotSingle[0], "expected no duplicate [SUI]")
}

func TestSanitizeSubtitleTypography(t *testing.T) {
	in := "Кэнди\u2011пинк магический флип\u2011фон \u00A0 \u200B тест\u2013слово ‘кавычки’ “двойные”"
	want := "Кэнди-пинк магический флип-фон    тест-слово 'кавычки' \"двойные\""
	require.Equal(t, want, SanitizeTypography(in), "SanitizeTypography(%q)", in)
}

func TestSanitizeKeepsEmojiSequences(t *testing.T) {
	in := "😂 👨‍👩‍👧 ✈️ ♪"
	require.Equal(t, in, SanitizeTypography(in), "emoji sequences must stay unchanged")
}

func TestParseJSONLines(t *testing.T) {
	res, err := parseJSONLines(`["Привет", "Пока ♪"]`, 2)
	require.NoError(t, err)
	require.Equal(t, []string{"Привет", "Пока ♪"}, res)

	res, err = parseJSONLines("```json\n[\"Да\"]\n```", 1)
	require.NoError(t, err)
	require.Equal(t, []string{"Да"}, res)

	_, err = parseJSONLines(`["Привет"]`, 2)
	require.Error(t, err, "count mismatch")
	_, err = parseJSONLines(`["Привет", " "]`, 2)
	require.Error(t, err, "empty line")
	_, err = parseJSONLines(`not json`, 1)
	require.Error(t, err)
}

func TestTextLooksTarget(t *testing.T) {
	require.True(t, TextLooksTarget([]string{"Привет", "Как дела?"}, "ru"))
	require.False(t, TextLooksTarget([]string{"Hello", "How are you?"}, "ru"))
	require.False(t, TextLooksTarget(nil, "ru"))
}

func TestCheckTarget(t *testing.T) {
	for _, tt := range []struct {
		lang  string
		lines []string
		ok    bool
	}{
		{"ru", []string{"Привет", "one two", "three four", "five six"}, true},
		{"ru", []string{"Привет", "one two", "three four", "five six", "seven eight"}, false},
		{"ru", []string{"Thank you so much", "See you tomorrow"}, false},
		{"ru", []string{"안녕하세요"}, false},
		{"ru-RU", []string{"Wonyoung, привет!"}, true},
		{"ru", []string{"♪", "..."}, true},
		{"ru", []string{"♪", "Hello", "World", "Bye"}, false},
		{"ru", []string{"♪", "♪", "♪", "Привет", "World"}, true},
		{"ru", nil, false},
		{"ko", []string{"안녕하세요"}, true},
		{"en", []string{"안녕하세요"}, false},
	} {
		require.Equal(t, tt.ok, checkTarget(tt.lines, tt.lang) == nil, "%s %q", tt.lang, tt.lines)
	}
}
