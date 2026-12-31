package downloader

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"gemfactory/internal/translate"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// stubHTTP answers every request of the shared client, so nothing reaches the network.
func stubHTTP(t *testing.T, h func(*http.Request) (int, string)) {
	t.Helper()
	old := httpClient.Transport
	t.Cleanup(func() { httpClient.Transport = old })
	httpClient.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		status, body := h(r)
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
}

const subsVID = "dQw4w9WgXcQ"

func oneCue(text string) string {
	return "WEBVTT\n\n00:00:00.000 --> 00:00:02.000\n" + text + "\n"
}

func subsFixture(t *testing.T, lang string) (*Service, *SourceMeta, subtitleRequest) {
	t.Helper()
	t.Setenv("BGUTIL_POT_URL", "")
	s := newTestService(t)
	noWait := func(context.Context, time.Duration) error { return nil }
	s.ytdlp.wait, s.subs.wait = noWait, noWait
	s.ytdlp.run = func(context.Context, ytdlpRun) ([]byte, string, error) {
		t.Error("yt-dlp must not run")
		return nil, "", errors.New("unexpected")
	}
	meta := &SourceMeta{Subtitles: map[string][]SubtitleTrack{"en": {{URL: "https://www.youtube.com/api/timedtext?v=" + subsVID}}}}
	dir := t.TempDir()
	return s, meta, subtitleRequest{
		url: "https://www.youtube.com/watch?v=" + subsVID, videoID: subsVID, lang: lang, endMs: 5000,
		dir: dir, outPath: filepath.Join(dir, "out.vtt"), onTranslate: func(string) {},
	}
}

func gemini(t *testing.T, status int, text string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status != http.StatusOK {
			_, _ = w.Write([]byte(`{"error":{"code":400,"message":"model is gone","status":"INVALID_ARGUMENT"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": text}}}}}})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv.URL)
	t.Setenv("GEMINI_API_KEY", "test-key")
}

func TestSubsGeminiTranslationKeepsCueLines(t *testing.T) {
	gemini(t, http.StatusOK, `["– Привет","Как дела?"]`)
	stubHTTP(t, func(*http.Request) (int, string) { return 200, oneCue("- Hi\nHow are you?") })
	s, meta, r := subsFixture(t, "ru")

	_, by, err := s.subs.forClip(context.Background(), meta, r)
	require.NoError(t, err)
	require.Equal(t, "gemini/gemini-3.5-flash-lite", by)
	got, err := os.ReadFile(r.outPath)
	require.NoError(t, err)
	require.Equal(t, "WEBVTT\nKind: captions\nLanguage: ru\n\n00:00:00.000 --> 00:00:02.000\n- Привет\nКак дела?\n\n", string(got))
}

func TestSubsLLMFailureFallsBackToYouTube(t *testing.T) {
	gemini(t, http.StatusBadRequest, "")
	translated := "Привет"
	var tlang []string
	stubHTTP(t, func(r *http.Request) (int, string) {
		if l := r.URL.Query().Get("tlang"); l != "" {
			tlang = append(tlang, l)
			return 200, oneCue(translated)
		}
		return 200, oneCue("Hello there my friend")
	})

	s, meta, r := subsFixture(t, "ru-RU")
	_, by, err := s.subs.forClip(context.Background(), meta, r)
	require.NoError(t, err)
	require.Equal(t, "youtube/auto-translate-fallback", by)
	require.Equal(t, []string{"ru"}, tlang, "auto-translate takes the bare language code")
	require.Equal(t, []string{"Привет"}, vttTextLines(r.outPath))

	translated = "Hello there my friend"
	s, meta, r = subsFixture(t, "ru")
	_, _, err = s.subs.forClip(context.Background(), meta, r)
	require.ErrorContains(t, err, "model is gone")
	require.ErrorContains(t, err, "returned no ru text")
	require.Equal(t, []string{translated}, vttTextLines(r.outPath), "a failed fallback keeps the source subtitles")
}

func TestSubsBothTranslationsFailedMessage(t *testing.T) {
	gemini(t, http.StatusBadRequest, "")
	stubHTTP(t, func(r *http.Request) (int, string) {
		if r.URL.Query().Get("tlang") != "" {
			return 429, ""
		}
		return 200, oneCue("Hello there my friend")
	})
	s, meta, r := subsFixture(t, "ru")
	_, _, err := s.subs.forClip(context.Background(), meta, r)
	require.ErrorIs(t, err, errRateLimited, "the log keeps YouTube's answer")
	require.Equal(t, errTranslation.Error(), userMessage(err))

	ctx, cancel := context.WithCancel(context.Background())
	s, meta, r = subsFixture(t, "ru")
	r.onTranslate = func(string) { cancel() }
	_, _, err = s.subs.forClip(ctx, meta, r)
	require.Equal(t, "Download cancelled.", userMessage(err))

	ctx, cancel = context.WithCancel(context.Background())
	s, meta, r = subsFixture(t, "ru")
	require.NoError(t, os.WriteFile(filepath.Join(r.dir, "fullsubs_"+subsVID+".en-ru.vtt"), []byte(oneCue("Привет")), 0o600))
	r.onTranslate = func(string) { cancel() }
	_, _, err = s.subs.forClip(ctx, meta, r)
	require.ErrorIs(t, err, context.Canceled, "a cached auto-translation must not hide the cancel")
}

func TestSubsFetchErrorNamesBothPaths(t *testing.T) {
	stubHTTP(t, func(*http.Request) (int, string) { return 429, "" })
	s, meta, r := subsFixture(t, "en")
	ytErr := errors.New("yt-dlp broke")
	s.ytdlp.run = func(_ context.Context, run ytdlpRun) ([]byte, string, error) {
		require.Equal(t, "--", run.args[len(run.args)-2], "the URL must not be read as an option")
		return nil, "", ytErr
	}
	_, _, err := s.subs.forClip(context.Background(), meta, r)
	require.ErrorIs(t, err, ytErr)
	require.ErrorIs(t, err, errRateLimited)
}

func TestSubsRetriesEmptyDirectResponses(t *testing.T) {
	calls := 0
	stubHTTP(t, func(*http.Request) (int, string) {
		if calls++; calls <= 4 {
			return 200, ""
		}
		return 200, oneCue("second try")
	})
	s, meta, r := subsFixture(t, "en")
	_, _, err := s.subs.forClip(context.Background(), meta, r)
	require.NoError(t, err)
	require.Equal(t, []string{"second try"}, vttTextLines(r.outPath))
}

func TestSubsConcurrentClipsDownloadOnce(t *testing.T) {
	var calls atomic.Int32
	stubHTTP(t, func(*http.Request) (int, string) {
		calls.Add(1)
		time.Sleep(20 * time.Millisecond)
		return 200, oneCue("hi")
	})
	s, meta, r := subsFixture(t, "en")
	var wg sync.WaitGroup
	for i := range 6 {
		req := r
		req.outPath += string(rune('a' + i))
		wg.Go(func() {
			_, _, err := s.subs.forClip(context.Background(), meta, req)
			require.NoError(t, err)
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, calls.Load())
}

func TestSubsPOTokenIsBoundToTheSession(t *testing.T) {
	var bindings, pots []string
	visitors := 0
	stubHTTP(t, func(r *http.Request) (int, string) {
		switch r.URL.Path {
		case "/youtubei/v1/player":
			visitors++
			return 200, `{"responseContext":{"visitorData":"visitor-` + string(rune('0'+visitors)) + `"}}`
		case "/get_pot":
			var body map[string]string
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			bindings = append(bindings, body["content_binding"])
			return 200, `{"poToken":"tok-` + body["content_binding"] + `"}`
		}
		pots = append(pots, r.URL.Query().Get("pot"))
		if len(pots) <= 2 {
			return 200, ""
		}
		return 200, oneCue("ok")
	})
	t.Setenv("BGUTIL_POT_URL", "http://bgutil.invalid/")
	require.NoError(t, (&timedtext{}).download(context.Background(), "https://www.youtube.com/api/timedtext?v=x", "", filepath.Join(t.TempDir(), "a.vtt")))
	require.Equal(t, []string{"visitor-1", "visitor-2"}, bindings, "an empty body drops the session and its token")
	require.Equal(t, []string{"tok-visitor-1", "tok-visitor-1", "tok-visitor-2"}, pots)
}

func TestSubsSourcePriority(t *testing.T) {
	meta := func(keys ...string) *SourceMeta {
		m := &SourceMeta{Subtitles: map[string][]SubtitleTrack{}}
		for _, k := range keys {
			m.Subtitles[k] = []SubtitleTrack{{URL: "u"}}
		}
		return m
	}
	for _, tt := range []struct {
		have []string
		want string
	}{
		{[]string{"en", "ja", "ko", "de"}, "ko"},
		{[]string{"en", "ja", "de"}, "ja"},
		{[]string{"en", "de"}, "en"},
		{[]string{"vi", "de", "es"}, "de"},
	} {
		res, err := ResolveSubtitleTrack(meta(tt.have...), "fr", nil, false)
		require.NoError(t, err)
		require.Equal(t, tt.want, res.SourceLang, "%v", tt.have)
		require.Equal(t, "fr", res.TargetLang)
	}
}

func TestSubsParseVTTKeepsNumericAndRollingText(t *testing.T) {
	cues := parseVTT([]byte("WEBVTT\n\n00:00:01.000 --> 00:00:02.000\n2024\n\n00:00:02.000 --> 00:00:03.000\nso we go\n\n00:00:03.000 --> 00:00:04.000\nso we go\n"))
	require.Len(t, cues, 3)
	require.Equal(t, []string{"2024"}, cues[0].lines)
	require.Equal(t, []string{"so we go"}, cues[2].lines)
}

func TestSubsLongTitleCaption(t *testing.T) {
	got := FormatCaption(strings.Repeat("<아>", 2000), []string{"#tag"})
	require.True(t, utf8.ValidString(got))
	require.True(t, strings.HasSuffix(got, "…</b>\n\n#tag"), got)
	require.Less(t, utf8.RuneCountInString(got), 1024)
}

func TestSubsMetadataCache(t *testing.T) {
	s := newTestService(t)
	var calls atomic.Int32
	s.ytdlp.run = func(_ context.Context, run ytdlpRun) ([]byte, string, error) {
		calls.Add(1)
		time.Sleep(20 * time.Millisecond)
		base := run.args[slices.Index(run.args, "-o")+1]
		return nil, "", os.WriteFile(base+".info.json", []byte(`{"id":"x"}`), 0644)
	}
	extract := func() {
		meta, err := s.ExtractMetadata(context.Background(), "https://youtu.be/"+subsVID, subsVID, "")
		require.NoError(t, err)
		require.Equal(t, "x", meta.ID)
	}
	require.NoError(t, os.MkdirAll(s.workbenchDir(subsVID), 0755))

	var wg sync.WaitGroup
	for range 6 {
		wg.Go(extract)
	}
	wg.Wait()
	require.EqualValues(t, 1, calls.Load(), "parallel jobs share one extraction")

	old := time.Now().Add(-61 * time.Minute)
	require.NoError(t, os.Chtimes(s.infoPath(subsVID), old, old))
	extract()
	require.EqualValues(t, 2, calls.Load(), "track URLs expire, so must the cache")

	require.NoError(t, os.WriteFile(s.infoPath(subsVID), []byte(`{"id":`), 0644))
	extract()
	require.EqualValues(t, 3, calls.Load(), "a broken cache file is replaced")

	_, err := s.ExtractMetadata(context.Background(), "--exec=id", subsVID, "")
	require.Error(t, err)
	_, err = s.ExtractMetadata(context.Background(), "https://youtu.be/"+subsVID, "../other", "")
	require.ErrorContains(t, err, "mismatch")
}

func FuzzSubsTrimVTT(f *testing.F) {
	f.Add([]byte(sampleVTT), uint32(4000), uint32(10000))
	f.Add([]byte("00:00:05 --> 00:00:03\nx\n\n --> \ny"), uint32(0), uint32(1))
	f.Fuzz(func(t *testing.T, data []byte, from, length uint32) {
		dir := t.TempDir()
		in, out := filepath.Join(dir, "in.vtt"), filepath.Join(dir, "out.vtt")
		require.NoError(t, os.WriteFile(in, data, 0644))
		start, end := float64(from), float64(from)+float64(length)
		n, err := TrimVTTFile(in, start, end, out)
		require.NoError(t, err)
		want := 0
		for _, c := range parseVTT(data) {
			require.NotEmpty(t, c.lines)
			require.GreaterOrEqual(t, c.start, 0.0)
			if c.start < end && c.end > start {
				want++
			}
		}
		require.Equal(t, want, n, "every overlapping cue is kept")
	})
}

func FuzzSubsNetscape(f *testing.F) {
	f.Add(".youtube.com\tTRUE\t/\tTRUE\t1893456000\tSID\tabc")
	f.Add("#HttpOnly_.\tFALSE\t/\tFALSE\t1e300\tn")
	f.Fuzz(func(t *testing.T, content string) {
		rows := SplitNetscape(content)
		cookies := ParseNetscapeCookies(content)
		require.LessOrEqual(t, len(cookies), len(rows))
		for _, c := range cookies {
			require.NoError(t, c.Valid())
			require.NotEmpty(t, strings.TrimPrefix(c.Domain, "."))
			require.True(t, strings.HasPrefix(c.Path, "/"))
		}
	})
}

func TestSubsTrimKeepsUnsortedCues(t *testing.T) {
	in := writeTemp(t, "WEBVTT\n\n00:01:00.000 --> 00:01:01.000\nsign on screen\n\n00:00:01.000 --> 00:00:02.000\nspoken\n")
	out := filepath.Join(t.TempDir(), "o.vtt")
	n, err := TrimVTTFile(in, 0, 5000, out)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, []string{"spoken"}, vttTextLines(out))
}

func TestSubsJSON3TextSurvivesTheVTTRoundTrip(t *testing.T) {
	vtt, err := json3ToVTT([]byte(`{"events":[{"tStartMs":0,"dDurationMs":1000,"segs":[{"utf8":"a --> b\n\nI <3 & you"}]}]}`))
	require.NoError(t, err)
	cues := parseVTT(vtt)
	require.Len(t, cues, 1)
	require.Equal(t, []string{"a --&gt; b", "I &lt;3 &amp; you"}, cues[0].lines)
}

func FuzzSubsJSON3Trim(f *testing.F) {
	f.Add("hello\n\nworld", uint32(500), uint32(1000), uint32(0), uint32(2000))
	f.Add("a --> b <c>", uint32(0), uint32(1), uint32(0), uint32(1))
	f.Fuzz(func(t *testing.T, text string, start, dur, from, length uint32) {
		if !utf8.ValidString(text) || strings.ContainsAny(text, "<>&\r") || strings.TrimSpace(text) == "" {
			t.Skip()
		}
		payload, err := json.Marshal(map[string]any{"events": []any{map[string]any{"tStartMs": start, "dDurationMs": dur, "segs": []any{map[string]any{"utf8": text}}}}})
		require.NoError(t, err)
		var want []string
		for _, l := range strings.Split(translate.SanitizeTypography(text), "\n") {
			if strings.TrimSpace(l) != "" {
				want = append(want, l)
			}
		}
		if len(want) == 0 {
			t.Skip()
		}
		vtt, err := json3ToVTT(payload)
		require.NoError(t, err)
		dir := t.TempDir()
		in, out := filepath.Join(dir, "in.vtt"), filepath.Join(dir, "out.vtt")
		require.NoError(t, os.WriteFile(in, vtt, 0644))
		end := float64(from) + float64(length)
		n, err := TrimVTTFile(in, float64(from), end, out)
		require.NoError(t, err)
		if float64(start) >= end || float64(start)+float64(dur) <= float64(from) {
			require.Zero(t, n)
			return
		}
		require.Equal(t, 1, n)
		require.Equal(t, want, vttTextLines(out))
	})
}

func TestSubsRejectsNonSubtitlePayloads(t *testing.T) {
	for name, body := range map[string]string{
		"html with a comment": "<html><!-- consent --></html>",
		"json3 without text":  `{"events":[{"tStartMs":1,"segs":[{"utf8":"\n"}]}]}`,
	} {
		stubHTTP(t, func(*http.Request) (int, string) { return 200, body })
		t.Setenv("BGUTIL_POT_URL", "")
		out := filepath.Join(t.TempDir(), "a.vtt")
		err := (&timedtext{}).download(context.Background(), "https://www.youtube.com/api/timedtext?v=x", "", out)
		require.ErrorIs(t, err, errSubsNotServed, name)
		require.NoFileExists(t, out, name)
	}
}

func TestSubsCookiesAreScopedToTheirDomain(t *testing.T) {
	line := func(domain, sub, expiry, name string) string {
		return strings.Join([]string{domain, sub, "/", "TRUE", expiry, name, "v"}, "\t") + "\n"
	}
	file := filepath.Join(t.TempDir(), "c.txt")
	require.NoError(t, os.WriteFile(file, []byte(
		line(".youtube.com", "TRUE", "0", "domain")+
			line("www.youtube.com", "FALSE", "4102444800", "host")+
			line("youtube.com", "FALSE", "0", "apexonly")+
			line(".youtube.com", "TRUE", "1", "expired")+
			line(".example.com", "TRUE", "0", "foreign")), 0600))
	var sent []string
	stubHTTP(t, func(r *http.Request) (int, string) {
		for _, c := range r.Cookies() {
			sent = append(sent, c.Name)
		}
		return 200, ""
	})
	_, err := fetchTimedtext(context.Background(), "https://www.youtube.com/api/timedtext", file)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"domain", "host"}, sent)
}

func TestSubsParseNetscapeRejectsBadRows(t *testing.T) {
	got := ParseNetscapeCookies(strings.Join([]string{
		".a.com TRUE / TRUE 0 spaces v",
		".a.com\tMAYBE\t/\tTRUE\t0\tflag\tv",
		".a.com\tTRUE\trelative\tTRUE\t0\tpath\tv",
		".a.com\tTRUE\t/\tTRUE\t0\tbad name\tv",
		".\tFALSE\t/\tTRUE\t0\tnodomain\tv",
		".A.com\tFALSE\t/\tTRUE\t0\tok\tv",
	}, "\n"))
	require.Len(t, got, 1)
	require.Equal(t, "ok", got[0].Name)
	require.Equal(t, "a.com", got[0].Domain)
}

func TestSubsDisplayTitleSources(t *testing.T) {
	require.Empty(t, DisplayTitle(nil))
	for want, m := range map[string]SourceMeta{
		"full title here": {Title: "full ti…", Description: " full title here \nmore"},
		"only desc":       {Description: "only desc\nmore"},
		"own title":       {Title: " own title ", Description: "something else"},
		"...":             {Title: "...", Description: "not a prefix"},
		"alt":             {Title: "own", AltTitle: " alt "},
	} {
		require.Equal(t, want, DisplayTitle(&m))
	}
}
