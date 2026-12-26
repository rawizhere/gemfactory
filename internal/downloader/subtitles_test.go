package downloader

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const sampleVTT = `WEBVTT
Kind: captions
Language: en

1
00:00:00.500 --> 00:00:03.000
Hello world

00:00:04.000 --> 00:00:06.000 align:start size:50%
Second line text

00:00:09.900 --> 00:00:12.500
Third cue with <c>tag</c> content

00:00:20.000 --> 00:00:25.000
Outside window
`

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "in.vtt")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTrimVTTFileOverlapAndShift(t *testing.T) {
	in := writeTemp(t, sampleVTT)
	out := filepath.Join(t.TempDir(), "trimmed.vtt")

	n, err := TrimVTTFile(in, 4000, 10000, out)
	require.NoError(t, err)

	data, err := os.ReadFile(out)
	require.NoError(t, err)
	got := string(data)

	// First cue (0.5-3.0s) ends exactly at... no, ends before start -> excluded.
	require.NotContains(t, got, "Hello world", "cue fully before clip start must be excluded")
	// Second cue overlaps start; shifted to 0.
	require.Contains(t, got, "00:00:00.000 --> 00:00:02.000", "overlapping cue not shifted correctly:\n%s", got)
	require.Contains(t, got, "Second line text", "overlapping cue not shifted correctly:\n%s", got)
	// Third cue fully inside; shifted by 4s; tag stripped; cue settings dropped.
	require.Contains(t, got, "00:00:05.900 --> 00:00:08.500", "inside cue not shifted correctly:\n%s", got)
	require.NotContains(t, got, "<c>", "<c> tags must be removed")
	require.NotContains(t, got, "align:start", "cue settings must be dropped")
	// Cue starting at clip end excluded.
	require.NotContains(t, got, "Outside window", "cue outside the clip window must be excluded")
	require.Equal(t, 2, n, "expected 2 cues kept")
	require.True(t, strings.HasPrefix(got, "WEBVTT\nKind: captions\nLanguage: en\n"), "missing canonical header:\n%s", got)
}

func TestTrimVTTFileCueEndingAtStartExcluded(t *testing.T) {
	in := writeTemp(t, "WEBVTT\n\n00:00:00.000 --> 00:00:04.000\nends at start\n\n00:00:04.000 --> 00:00:08.000\nstarts at start\n")
	out := filepath.Join(t.TempDir(), "t.vtt")

	n, err := TrimVTTFile(in, 4000, 8000, out)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	require.NoError(t, err)
	got := string(data)
	require.NotContains(t, got, "ends at start", "cue ending exactly at clip start must be excluded")
	require.Contains(t, got, "starts at start", "cue starting exactly at clip start must be included")
	require.Equal(t, 1, n)
}

func TestTrimVTTFileEmptyResult(t *testing.T) {
	in := writeTemp(t, sampleVTT)
	out := filepath.Join(t.TempDir(), "empty.vtt")

	n, err := TrimVTTFile(in, 100000, 200000, out)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("expected 0 cues, got %d", n)
	}
}

func TestTrimVTTFileYouTubeAutoSubFormat(t *testing.T) {
	// Mirrors the real YouTube auto-caption (rolling cue) format: word-level <c>/<00:00:00.546> tags, whitespace-only filler lines and echo cues.
	in := writeTemp(t, `WEBVTT
Kind: captions
Language: en

00:00:00.080 --> 00:00:03.310 align:start position:0%
 
Will <00:00:00.546><c>they </c><00:00:01.012><c>see </c>

00:00:03.310 --> 00:00:03.320 align:start position:0%
Will they see
 
00:00:10.000 --> 00:00:12.000 align:start position:0%
 
To <00:00:11.000><c>window </c>

00:00:12.000 --> 00:00:12.010 align:start position:0%
To window
 
00:00:23.500 --> 00:00:26.000 align:start position:0%
 
Inside <00:00:24.000><c>limits </c>
`)
	out := filepath.Join(t.TempDir(), "trimmed.vtt")

	n, err := TrimVTTFile(in, 23000, 27000, out)
	require.NoError(t, err)
	data, err := os.ReadFile(out)
	require.NoError(t, err)
	got := string(data)

	require.Equal(t, 1, n, "want 1 cue:\n%s", got)
	// Text of cues outside the window must not leak in as timing-less blocks.
	require.NotContains(t, got, "Will", "text from skipped cues leaked:\n%s", got)
	require.NotContains(t, got, "window", "text from skipped cues leaked:\n%s", got)
	require.NotContains(t, got, "To", "text from skipped cues leaked:\n%s", got)
	// Every kept block must carry a timing line; inline tags stripped.
	require.Contains(t, got, "00:00:00.500 --> 00:00:03.000\nInside limits", "kept cue missing or malformed:\n%s", got)
	require.NotContains(t, got, "<c>", "inline tags must be stripped:\n%s", got)
	require.NotContains(t, got, "<00:00:", "inline tags must be stripped:\n%s", got)
}

func TestVideoIDFromURL(t *testing.T) {
	cases := map[string]string{
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ":        "dQw4w9WgXcQ",
		"https://youtu.be/dQw4w9WgXcQ?t=42":                  "dQw4w9WgXcQ",
		"https://www.youtube.com/shorts/dQw4w9WgXcQ":         "dQw4w9WgXcQ",
		"https://www.youtube.com/live/dQw4w9WgXcQ?feature=x": "dQw4w9WgXcQ",
		"dQw4w9WgXcQ": "dQw4w9WgXcQ",
		"https://www.tiktok.com/@user/video/7123456789012345":                  "tt_7123456789012345",
		"https://vm.tiktok.com/ZM8abc123/":                                     "tt_ZM8abc123",
		"https://www.instagram.com/p/Deq1TVCkU2h/?utm_source=ig_web_copy_link": "ig_Deq1TVCkU2h",
		"https://www.instagram.com/reel/Dep3CZWR5P1/":                          "ig_Dep3CZWR5P1",
		"https://instagram.com/kiiikiii.official/p/Deq1TVCkU2h":                "ig_Deq1TVCkU2h",
		"https://x.com/sukykiii/status/2112165463400808469?s=20":               "tw_2112165463400808469",
		"https://twitter.com/i/web/status/2112165463400808469":                 "tw_2112165463400808469",
		"https://mobile.twitter.com/user/statuses/2112165463400808469":         "tw_2112165463400808469",
	}
	for raw, want := range cases {
		got, err := videoIDFromURL(raw)
		require.NoError(t, err, "videoIDFromURL(%q)", raw)
		require.Equal(t, want, got, "videoIDFromURL(%q)", raw)
	}
	_, err := videoIDFromURL("https://example.com/video")
	require.Error(t, err, "expected error for unsupported URL")

	require.True(t, IsTikTokURL("https://www.tiktok.com/@user/video/123"))
	require.True(t, IsShortsURL("https://youtube.com/shorts/dQw4w9WgXcQ"))
	require.False(t, IsShortsURL("https://youtube.com/shorts/abc"), "short ID must be 11 chars")
	require.True(t, IsDirectDownloadURL("https://vm.tiktok.com/123"), "expected true for direct download helpers")
	require.True(t, IsDirectDownloadURL("https://www.instagram.com/reel/Dep3CZWR5P1/"))
	require.True(t, IsDirectDownloadURL("https://x.com/u/status/2112165463400808469"))
	require.False(t, IsPostURL("https://www.instagram.com/kiiikiii.official/"), "profile is not a post")
	require.False(t, IsPostURL("https://x.com/sukykiii"), "profile is not a post")
	require.False(t, IsPostURL("https://box.com/u/status/1"), "only x.com/twitter.com hosts")
	require.Equal(t, "https://youtu.be/dQw4w9WgXcQ", ExtractFirstURL("Check this: https://youtu.be/dQw4w9WgXcQ!"))
}

func TestResolveSubtitleTrack(t *testing.T) {
	meta := &SourceMeta{
		Subtitles: map[string][]SubtitleTrack{
			"en":    {{Ext: "vtt", URL: "https://example.com/en"}},
			"en-US": {{Ext: "vtt", URL: "https://example.com/en-us"}},
			"ko":    {{Ext: "vtt", URL: "https://example.com/ko"}},
		},
		AutomaticCaptions: map[string][]SubtitleTrack{
			"fr": {{Ext: "vtt", URL: "https://example.com/auto-fr"}},
		},
	}

	koRes, err := ResolveSubtitleTrack(meta, "ko", nil, false)
	require.NoError(t, err)
	require.Equal(t, "ko", koRes.FinalLang, "want ko direct: %+v", koRes)
	require.Empty(t, koRes.TargetLang, "want ko direct: %+v", koRes)

	enUSRes, err := ResolveSubtitleTrack(meta, "en-US", nil, false)
	require.NoError(t, err)
	require.Equal(t, "en-US", enUSRes.FinalLang, "want en-US direct: %+v", enUSRes)
	require.Empty(t, enUSRes.TargetLang, "want en-US direct: %+v", enUSRes)

	ruRes, err := ResolveSubtitleTrack(meta, "ru", nil, false)
	require.NoError(t, err)
	require.Equal(t, "ru", ruRes.FinalLang)
	require.Equal(t, "ru", ruRes.TargetLang, "want translated from ko to ru: %+v", ruRes)
	require.Equal(t, "ko", ruRes.SourceLang, "want translated from ko to ru: %+v", ruRes)

	// With allowDirectRU=true (nollm), a manual ru track is used directly without translation.
	metaWithRU := &SourceMeta{
		Subtitles: map[string][]SubtitleTrack{
			"en": {{Ext: "vtt", URL: "https://example.com/en"}},
			"ru": {{Ext: "vtt", URL: "https://example.com/ru"}},
		},
	}
	ruDirect, err := ResolveSubtitleTrack(metaWithRU, "ru", []string{"en", "ko"}, true)
	require.NoError(t, err)
	require.Equal(t, "ru", ruDirect.FinalLang)
	require.Equal(t, "ru", ruDirect.SourceLang)
	require.Empty(t, ruDirect.TargetLang)

	// With allowDirectRU=false (LLM mode), manual ru track is still skipped in favor of sourcePref.
	ruLLM, err := ResolveSubtitleTrack(metaWithRU, "ru", []string{"en", "ko"}, false)
	require.NoError(t, err)
	require.Equal(t, "en", ruLLM.SourceLang)
	require.Equal(t, "ru", ruLLM.TargetLang)

	autoFr := &SourceMeta{
		AutomaticCaptions: map[string][]SubtitleTrack{"fr": {{Ext: "vtt", URL: "https://example.com/auto-fr"}}},
	}
	_, err = ResolveSubtitleTrack(autoFr, "fr", nil, false)
	require.Error(t, err, "expected error when only auto captions exist")

	autoOnly := &SourceMeta{
		AutomaticCaptions: map[string][]SubtitleTrack{"ko": {{Ext: "vtt", URL: "https://example.com/auto-ko"}}},
	}
	_, err = ResolveSubtitleTrack(autoOnly, "en", nil, false)
	require.Error(t, err, "expected error when only auto captions exist")

	emptyMeta := &SourceMeta{}
	_, err = ResolveSubtitleTrack(emptyMeta, "en", nil, false)
	require.Error(t, err, "expected error when no subtitles exist")

	regionalMeta := &SourceMeta{
		Subtitles: map[string][]SubtitleTrack{
			"pt-BR": {{Ext: "vtt", URL: "https://example.com/pt-br"}},
			"ru-RU": {{Ext: "vtt", URL: "https://example.com/ru-ru"}},
		},
	}
	regRes, err := ResolveSubtitleTrack(regionalMeta, "ru", nil, false)
	require.NoError(t, err)
	require.Equal(t, "pt-BR", regRes.SourceLang)
	require.Equal(t, "ru", regRes.TargetLang)
}

func TestResolveSubtitleTrackKeepsRegions(t *testing.T) {
	tracks := func(keys ...string) map[string][]SubtitleTrack {
		subs := map[string][]SubtitleTrack{}
		for _, k := range keys {
			subs[k] = []SubtitleTrack{{Ext: "vtt", URL: "https://example.com/" + k}}
		}
		return subs
	}
	for _, tt := range []struct {
		name           string
		meta           SourceMeta
		requested      string
		pref           []string
		source, target string
	}{
		{"exact region", SourceMeta{Subtitles: tracks("zh", "zh-CN", "zh-TW")}, "zh-TW", nil, "zh-TW", ""},
		{"region in another case", SourceMeta{Subtitles: tracks("pt-BR", "pt-PT")}, "pt-br", nil, "pt-BR", ""},
		{"base language", SourceMeta{Subtitles: tracks("pt", "pt-PT")}, "pt-BR", nil, "pt", ""},
		{"another region", SourceMeta{Subtitles: tracks("en-GB", "ko")}, "en-US", nil, "en-GB", ""},
		{"any region of a base request", SourceMeta{Subtitles: tracks("en", "pt-BR")}, "pt", nil, "pt-BR", ""},
		{"video language", SourceMeta{Language: "zh-TW", Subtitles: tracks("en", "zh-CN", "zh-TW")}, "ru", nil, "zh-TW", "ru"},
		{"preferred region", SourceMeta{Subtitles: tracks("en", "pt-BR", "pt-PT")}, "ru", []string{"pt-PT"}, "pt-PT", "ru"},
		{"regional target", SourceMeta{Subtitles: tracks("en")}, "zh-TW", nil, "en", "zh-TW"},
		{"ru is never its own source", SourceMeta{Language: "ru-RU", Subtitles: tracks("en", "ru-RU")}, "ru", []string{"ru-RU"}, "en", "ru"},
	} {
		res, err := ResolveSubtitleTrack(&tt.meta, tt.requested, tt.pref, false)
		require.NoError(t, err, tt.name)
		final := tt.target
		if final == "" {
			final = tt.source
		}
		require.Equal(t, SubtitleTrackResolution{TrackURL: "https://example.com/" + tt.source, SourceLang: tt.source, TargetLang: tt.target, FinalLang: final}, *res, tt.name)
	}

	_, err := ResolveSubtitleTrack(&SourceMeta{Subtitles: tracks("ru", "ru-RU")}, "ru-RU", nil, false)
	require.ErrorIs(t, err, errNoSubtitles)
}

func TestFormatCaptionEscapesHTML(t *testing.T) {
	require.Equal(t, "<b>A &amp; B</b>\n\n#&lt;b&gt; #R&amp;B", FormatCaption("A & B", []string{"#<b>", "#R&B"}))
}

func TestFormatCaption(t *testing.T) {
	// TikTok case: title is truncated prefix of description.
	tiktokMeta := &SourceMeta{
		Title:       "Theburntpeanut talks about dating clankers..😂☠️#theburntpeanut #thebu...",
		Description: "Theburntpeanut talks about dating clankers..😂☠️#theburntpeanut #theburntpeanutclip #fyp",
		Tags:        []string{"theburntpeanut", "fyp", "funny"},
	}
	gotTikTok := FormatCaption(DisplayTitle(tiktokMeta), CaptionHashtags(tiktokMeta))
	require.LessOrEqual(t, strings.Count(gotTikTok, "Theburntpeanut"), 1, "expected no duplicate header for tiktok, got: %s", gotTikTok)
	require.Contains(t, gotTikTok, "#funny", "expected missing tag #funny to be added, got: %s", gotTikTok)

	// YouTube case: separate distinct title and description.
	ytMeta := &SourceMeta{
		Title:       "Kep1er WA DA DA",
		Description: "Official Dance Practice Video with long boilerplate",
		Tags:        []string{"Kep1er", "WADADA", "Kpop"},
	}
	gotYT := FormatCaption(DisplayTitle(ytMeta), CaptionHashtags(ytMeta))
	require.Contains(t, gotYT, "<b>Kep1er WA DA DA</b>", "expected title in bold, got: %s", gotYT)
	require.NotContains(t, gotYT, "Official Dance Practice Video", "expected no description body in minimalist mode, got: %s", gotYT)
	require.Contains(t, gotYT, "#Kep1er #WADADA #Kpop", "expected tags in caption, got: %s", gotYT)
}

func TestDisplayTitle(t *testing.T) {
	metaWithAlt := &SourceMeta{
		Title:    "아이돌이 결정사를 간다면",
		AltTitle: "If an Idol Goes to a Matchmaking Agency",
	}
	require.Equal(t, "If an Idol Goes to a Matchmaking Agency", DisplayTitle(metaWithAlt), "expected alt title when present")

	metaSame := &SourceMeta{
		Title:    "Hello World",
		AltTitle: "hello world",
	}
	require.Equal(t, "hello world", DisplayTitle(metaSame), "expected alt title")

	metaNoAlt := &SourceMeta{
		Title: "Hello World",
	}
	require.Equal(t, "Hello World", DisplayTitle(metaNoAlt), "expected original title when no alt")
}

func TestSplitDialogueLines(t *testing.T) {
	cases := map[string]string{
		"- Да. - Ой, ты меня испугал!": "- Да.\n- Ой, ты меня испугал!",
		"Обычная строка без диалога":   "Обычная строка без диалога",
		"I - I don't know":    "I - I don't know",
		"- А. - Б. - В.":      "- А.\n- Б.\n- В.",
		"Первая\n- Да. - Ой!": "Первая\n- Да.\n- Ой!",
	}
	for in, want := range cases {
		require.Equal(t, want, splitDialogueLines(in), "splitDialogueLines(%q)", in)
	}
}

const timedtextSampleURL = "https://www.youtube.com/api/timedtext?v=GcgUKMU3yzw&ei=ABC&caps=asr&opi=112496729&exp=xpo%2Cxpe&xoaf=5&hl=en&ip=0.0.0.0&ipbits=0&expire=1789785268&sparams=ip%2Cipbits%2Cexpire%2Cv%2Cei%2Ccaps%2Copi%2Cexp%2Cxoaf&signature=E4CA0B8A6F9CA0F8800D1108573AC5E98E4E285F.0B0ADD8E65A3DF062BB305E950F15841AA8FC743&key=yt8&lang=en&fmt=vtt&pot=oldpot"

func TestBuildTimedtextURL(t *testing.T) {
	got := buildTimedtextURL(timedtextSampleURL, "newpot", "vtt")
	u, err := url.Parse(got)
	require.NoError(t, err)
	q := u.Query()

	// Player client params appended (the proven fix for empty timedtext bodies).
	require.Equal(t, "2", q.Get("xorb"))
	require.Equal(t, "3", q.Get("xobt"))
	require.Equal(t, "3", q.Get("xovt"))
	require.Equal(t, "WEB", q.Get("c"))
	require.Equal(t, "UNIPLAYER", q.Get("cplayer"))
	require.Equal(t, "Firefox", q.Get("cbr"))
	require.Equal(t, "152.0", q.Get("cbrver"))
	require.Equal(t, "Windows", q.Get("cos"))
	require.Equal(t, "10.0", q.Get("cosver"))
	require.Equal(t, "DESKTOP", q.Get("cplatform"))
	require.NotEmpty(t, q.Get("cver"))

	// Fresh pot replaces any existing one, potc set alongside.
	require.Equal(t, "newpot", q.Get("pot"))
	require.Equal(t, "1", q.Get("potc"))
	require.Equal(t, "vtt", q.Get("fmt"))

	// Signature-bearing params pass through untouched.
	require.Equal(t, "E4CA0B8A6F9CA0F8800D1108573AC5E98E4E285F.0B0ADD8E65A3DF062BB305E950F15841AA8FC743", q.Get("signature"))
	require.Equal(t, "ip,ipbits,expire,v,ei,caps,opi,exp,xoaf", q.Get("sparams"))
	require.Equal(t, "GcgUKMU3yzw", q.Get("v"))
	require.Equal(t, "1789785268", q.Get("expire"))

	// No pot -> no potc, requested format wins.
	u2, err := url.Parse(buildTimedtextURL(timedtextSampleURL, "", "json3"))
	require.NoError(t, err)
	q2 := u2.Query()
	require.Empty(t, q2.Get("pot"))
	require.Empty(t, q2.Get("potc"))
	require.Equal(t, "json3", q2.Get("fmt"))
}

func TestJson3ToVTT(t *testing.T) {
	payload := `{"events":[{"tStartMs":500,"dDurationMs":2500,"segs":[{"utf8":"Hello "},{"utf8":"world"}]},{"tStartMs":4000,"dDurationMs":2000,"segs":[{"utf8":"\n"}]}]}`
	vtt, err := json3ToVTT([]byte(payload))
	require.NoError(t, err)
	got := string(vtt)
	require.Contains(t, got, "00:00:00.500 --> 00:00:03.000")
	require.Contains(t, got, "Hello world")
	require.NotContains(t, got, "00:00:04.000", "whitespace-only event must be dropped")
	require.True(t, strings.HasPrefix(got, "WEBVTT"))

	_, err = json3ToVTT([]byte(`{"events":[]}`))
	require.Error(t, err)
	_, err = json3ToVTT([]byte("not json"))
	require.Error(t, err)
}

func TestDownloadSubtitlesDirectVTTSuccess(t *testing.T) {
	var fmts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmts = append(fmts, r.URL.Query().Get("fmt"))
		_, _ = w.Write([]byte("WEBVTT\n\n00:00:00.000 --> 00:00:01.000\nhi\n"))
	}))
	defer srv.Close()

	out := filepath.Join(t.TempDir(), "subs.vtt")
	require.NoError(t, (&timedtext{}).download(context.Background(), srv.URL+"/api/timedtext?v=abc", "", out))
	require.Equal(t, []string{"vtt"}, fmts, "valid vtt on first try must not trigger json3 fallback")

	data, err := os.ReadFile(out)
	require.NoError(t, err)
	require.Contains(t, string(data), "hi")
}

func TestDownloadSubtitlesDirectJSON3Fallback(t *testing.T) {
	var fmts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmts = append(fmts, r.URL.Query().Get("fmt"))
		if r.URL.Query().Get("fmt") == "json3" {
			_, _ = w.Write([]byte(`{"events":[{"tStartMs":500,"dDurationMs":2500,"segs":[{"utf8":"Hello"}]}]}`))
			return
		}
		// YouTube-style failure: HTTP 200 with an empty body.
	}))
	defer srv.Close()

	out := filepath.Join(t.TempDir(), "subs.vtt")
	require.NoError(t, (&timedtext{}).download(context.Background(), srv.URL+"/api/timedtext?v=abc", "", out))
	require.Equal(t, []string{"vtt", "json3"}, fmts, "empty vtt body must trigger the json3 retry")

	data, err := os.ReadFile(out)
	require.NoError(t, err)
	require.Contains(t, string(data), "00:00:00.500 --> 00:00:03.000")
	require.Contains(t, string(data), "Hello")
}

func TestDownloadSubtitlesDirectEmptyBodyFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()

	out := filepath.Join(t.TempDir(), "subs.vtt")
	err := (&timedtext{}).download(context.Background(), srv.URL+"/api/timedtext?v=abc", "", out)
	require.ErrorContains(t, err, "invalid vtt content")
	_, statErr := os.Stat(out)
	require.Error(t, statErr, "no subtitle file must be written when every attempt returns an empty body")
}

func TestWithTranslationLang(t *testing.T) {
	got := withTranslationLang("https://www.youtube.com/api/timedtext?v=abc&lang=en&sparams=ip", "ru")
	u, err := url.Parse(got)
	require.NoError(t, err)
	require.Equal(t, "ru", u.Query().Get("tlang"))
	require.Equal(t, "en", u.Query().Get("lang"), "source params must survive")

	full, err := url.Parse(buildTimedtextURL(got, "pot", "vtt"))
	require.NoError(t, err)
	require.Equal(t, "ru", full.Query().Get("tlang"), "buildTimedtextURL must keep tlang")
}

func TestVTTTextLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.vtt")
	require.NoError(t, os.WriteFile(path, []byte("WEBVTT\nKind: captions\nLanguage: en\n\n00:00:00.000 --> 00:00:01.000\nПривет\nмир\n\n00:00:01.000 --> 00:00:02.000\nПока\n"), 0644))
	require.Equal(t, []string{"Привет", "мир", "Пока"}, vttTextLines(path))
}

func TestParseNetscapeCookies(t *testing.T) {
	content := "# Netscape HTTP Cookie File\n\n" +
		".youtube.com\tTRUE\t/\tTRUE\t1893456000\tSID\tabc\n" +
		"#HttpOnly_.youtube.com\tTRUE\t/\tTRUE\t1893456000\tHSID\txyz\n" +
		"youtube.com\tFALSE\t/\tFALSE\t0\tEMPTY\t\n" +
		"short\tline\n"
	cookies := ParseNetscapeCookies(content)
	require.Len(t, cookies, 3)
	require.Equal(t, ".youtube.com", cookies[0].Domain)
	require.Equal(t, "SID", cookies[0].Name)
	require.Equal(t, "abc", cookies[0].Value)
	require.True(t, cookies[0].Secure)
	require.False(t, cookies[0].HttpOnly)
	require.Equal(t, int64(1893456000), cookies[0].Expires.Unix())
	require.Equal(t, "HSID", cookies[1].Name)
	require.Equal(t, "xyz", cookies[1].Value)
	require.True(t, cookies[1].HttpOnly)
	require.Equal(t, "EMPTY", cookies[2].Name)
	require.Empty(t, cookies[2].Value)
	require.True(t, cookies[2].Expires.IsZero())
}

func TestParseVTTMalformedTimingKeepsOwnCue(t *testing.T) {
	data := []byte("WEBVTT\n\n" +
		"00:00:01.000 --> 00:00:02.000\nFirst\n\n" +
		"00:00:0x.000 --> 00:00:04.000\nBad start\n\n" +
		"00:00:05.000 --> broken\nBad end\n\n" +
		"00:00:07,000 --> 00:00:08,000\nComma\n")
	cues := parseVTT(data)
	require.Len(t, cues, 4)
	for i, want := range []struct {
		start, end float64
		text       string
	}{
		{1000, 2000, "First"},
		{2000, 4000, "Bad start"},
		{5000, 7000, "Bad end"},
		{7000, 8000, "Comma"},
	} {
		require.Equal(t, want.start, cues[i].start, "cue %d start", i)
		require.Equal(t, want.end, cues[i].end, "cue %d end", i)
		require.Equal(t, []string{want.text}, cues[i].lines, "cue %d text", i)
	}
}

func TestSubtitlesFallBackToYTDLP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	const vid = "dQw4w9WgXcQ"
	meta := &SourceMeta{Subtitles: map[string][]SubtitleTrack{"en": {{Ext: "vtt", URL: srv.URL + "/api/timedtext?v=" + vid}}}}
	s := newTestService(t)
	noWait := func(context.Context, time.Duration) error { return nil }
	s.ytdlp.wait, s.subs.wait = noWait, noWait
	dir := t.TempDir()
	r := subtitleRequest{
		url:     "https://www.youtube.com/watch?v=" + vid,
		videoID: vid,
		lang:    "en",
		endMs:   3000,
		dir:     dir,
		outPath: filepath.Join(dir, "out.vtt"),
	}

	write := func(run ytdlpRun, data string) error {
		return os.WriteFile(run.args[slices.Index(run.args, "-o")+1]+".en.vtt", []byte(data), 0644)
	}
	s.ytdlp.run = func(_ context.Context, run ytdlpRun) ([]byte, string, error) {
		require.NoError(t, write(run, "WEBVTT\n\n00:0"))
		return nil, "", newYTDLPError(errors.New("exit status 1"), "")
	}
	_, _, err := s.subs.forClip(context.Background(), meta, r)
	require.Equal(t, string(errSubsNotServed), userMessage(err))
	left, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, left, "a failed run leaves no partial file")

	s.ytdlp.run = func(context.Context, ytdlpRun) ([]byte, string, error) { return nil, "", nil }
	_, _, err = s.subs.forClip(context.Background(), meta, r)
	require.ErrorIs(t, err, errNoSubtitles, "yt-dlp found nothing to write")

	s.ytdlp.run = func(_ context.Context, run ytdlpRun) ([]byte, string, error) {
		return nil, "", write(run, sampleVTT)
	}
	path, translatedBy, err := s.subs.forClip(context.Background(), meta, r)
	require.NoError(t, err)
	require.Equal(t, r.outPath, path)
	require.Empty(t, translatedBy)

	r.startMs, r.endMs = 60000, 70000
	path, _, err = s.subs.forClip(context.Background(), meta, r)
	require.ErrorIs(t, err, errNoSubtitles)
	require.Empty(t, path, "nobody speaks there")
}

func TestSplitNetscapeKeepsRawLines(t *testing.T) {
	raw := "#HttpOnly_.x.com\tTRUE\t/\tTRUE\t1893456000.5\tid\t\"v1\""
	lines := SplitNetscape("# comment\n" + raw + "\r\n.x.com\tTRUE\t/\tTRUE\t0\tlast\n.x.com\tTRUE\n")
	require.Len(t, lines, 2)
	require.Equal(t, raw, lines[0].Raw)
	require.True(t, lines[0].HTTPOnly)
	require.Equal(t, ".x.com", lines[0].Fields[0])
	exp, err := lines[0].Expires()
	require.NoError(t, err)
	require.Equal(t, int64(1893456000), exp.Unix())
	require.Empty(t, lines[1].Fields[6], "a trimmed empty value still counts")

	for _, bad := range []string{"-1", "NaN", "inf", "soon"} {
		_, err := NetscapeLine{Fields: [7]string{4: bad}}.Expires()
		require.Error(t, err, bad)
	}
}
