package translate

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func fakeGemini(t *testing.T, h func(body string) (int, string)) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		status, body := h(string(data))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv.URL)
}

const okReply = `{"candidates":[{"content":{"parts":[{"text":"готово"}]}}]}`

func TestKeyRejected(t *testing.T) {
	for _, tt := range []struct {
		status int
		body   string
		want   bool
	}{
		{200, `{"name":"models/m"}`, false},
		{400, `{"error":{"code":400,"details":[{"reason":"API_KEY_INVALID"}]}}`, true},
		{401, `{"error":{"code":401}}`, true},
		{403, `{"error":{"code":403}}`, true},
		{404, `{"error":{"code":404}}`, false},
		{500, `{"error":{"code":500}}`, false},
	} {
		fakeGemini(t, func(string) (int, string) { return tt.status, tt.body })
		require.Equal(t, tt.want, KeyRejected(context.Background(), "k"), "%d", tt.status)
	}
	require.False(t, KeyRejected(context.Background(), ""))
}

func TestRejectedOptionsAreDroppedAndRetried(t *testing.T) {
	var bodies []string
	fakeGemini(t, func(body string) (int, string) {
		bodies = append(bodies, body)
		switch len(bodies) {
		case 1:
			return 400, `{"error":{"code":400,"message":"Thinking budget is not supported"}}`
		case 2:
			return 400, `{"error":{"code":400,"message":"safety_settings are not supported"}}`
		}
		return 200, okReply
	})
	out, err := Complete(context.Background(), Config{Key: "k", Model: "m", Thinking: "budget0"}, "s", "u", 0)
	require.NoError(t, err)
	require.Equal(t, "готово", out)
	require.Len(t, bodies, 3)
	require.Contains(t, bodies[0], "thinkingConfig")
	require.NotContains(t, bodies[1], "thinkingConfig")
	require.Contains(t, bodies[1], "safetySettings")
	require.NotContains(t, bodies[2], "safetySettings")
}

func TestUntranslatedOutputIsRequestedOnceMore(t *testing.T) {
	const same = `{"candidates":[{"content":{"parts":[{"text":"[\"Try again\"]"}]}}]}`
	const good = `{"candidates":[{"content":{"parts":[{"text":"[\"Ещё раз\"]"}]}}]}`
	for _, tt := range []struct {
		replies []string
		calls   int
		want    []string
	}{
		{[]string{good}, 1, []string{"Ещё раз"}},
		{[]string{same, good}, 2, []string{"Ещё раз"}},
		{[]string{same, same, good}, 2, nil},
	} {
		calls := 0
		fakeGemini(t, func(string) (int, string) { calls++; return 200, tt.replies[calls-1] })
		out, err := Translate(t.Context(), Config{Key: "k", Model: "m"}, []string{"Try again"}, "ru", "en", "")
		require.Equal(t, tt.want, out)
		require.Equal(t, tt.want == nil, err != nil)
		require.Equal(t, tt.calls, calls)
	}
}

func TestPostKeepsTheOriginalHashtags(t *testing.T) {
	fakeGemini(t, func(string) (int, string) {
		return 200, `{"candidates":[{"content":{"parts":[{"text":"Первый снег!\n@joy #первыйснег #Winter"}]}}]}`
	})
	out, err := Post(t.Context(), Config{Key: "k", Model: "m"}, "첫눈!\n@joy #첫눈 #Winter", "ru")
	require.NoError(t, err)
	require.Equal(t, "Первый снег!\n@joy #첫눈 #Winter", out)
}

func TestRestoreTokens(t *testing.T) {
	for _, tt := range []struct{ name, original, translated, want string }{
		{"reordered tokens stay", "@a met @b #x", "#x: @b и @a", "#x: @b и @a"},
		{"changed among kept", "#리브 #LIV #진경은", "#Лив #LIV #ЧинКёнын", "#리브 #LIV #진경은"},
		{"link", "see https://x.com/a-b?c=1#d now", "смотри https://x.com/a-b?c=1 сейчас", "смотри https://x.com/a-b?c=1#d сейчас"},
		{"repeated tag", "#눈 #눈", "#снег #снег", "#눈 #눈"},
		{"dropped tag", "#눈 #비", "#снег", "#снег"},
		{"kinds differ", "@눈", "#снег", "#снег"},
		{"no tokens", "hi", "привет", "привет"},
	} {
		require.Equal(t, tt.want, restoreTokens(tt.original, tt.translated), tt.name)
	}
}

func TestTranslatedSpeakerLabelIsNotDoubled(t *testing.T) {
	require.Equal(t,
		[]string{"Host: Попробуй ещё раз.", "Host: Внимание: старт", "Host: В 10:30.", "Host: Привет"},
		preserveSpeakerTags(
			[]string{"Host: Try again.", "Host: Attention: go", "Host: At 10:30.", "Host: Hi"},
			[]string{"Ведущий: Попробуй ещё раз.", "Внимание: старт", "В 10:30.", "Host: Привет"}))
}

func TestThinkingModes(t *testing.T) {
	for mode, want := range map[string]string{"default": "", "": "", "minimal": `"thinkingLevel":"MINIMAL"`, "budget0": `"thinkingBudget":0`} {
		var body string
		fakeGemini(t, func(b string) (int, string) { body = b; return 200, okReply })
		_, err := Complete(context.Background(), Config{Key: "k", Model: "m", Thinking: mode}, "s", "u", 0)
		require.NoError(t, err)
		if want == "" {
			require.NotContains(t, body, "thinkingConfig", mode)
			continue
		}
		require.Contains(t, strings.ReplaceAll(body, " ", ""), want, mode)
	}
}

func TestPostRepeatsTheTargetLanguageAfterThePost(t *testing.T) {
	var body string
	fakeGemini(t, func(b string) (int, string) { body = b; return 200, okReply })
	_, err := Post(context.Background(), Config{Key: "k", Model: "m"}, "hi", "ru")
	require.NoError(t, err)
	require.Contains(t, body, `Write the translation in Russian.`)
}

func TestRejectedLinesStayOutOfTheMessage(t *testing.T) {
	err := checkTarget([]string{"five six", "seven eight"}, "ru")
	require.ErrorContains(t, err, "2 of 2 lines rejected")
	require.NotContains(t, err.Error(), "five")
	rejected, ok := errors.AsType[*RejectedError](err)
	require.True(t, ok)
	require.Equal(t, []string{"five six", "seven eight"}, rejected.Lines)
}

func TestCheckTargetKeepsAJokeLeftInLatin(t *testing.T) {
	require.NoError(t, checkTarget([]string{"Понимаешь?", "Your Madistic(?)", "Your Majistic", "Опусти подбородок", "Your Majistick!", "Your Majistic!"}, "ru"))
}

func TestModelStatusesAreKeptPerKey(t *testing.T) {
	fakeGemini(t, func(body string) (int, string) {
		if body != "" {
			return 200, okReply
		}
		return 200, `{"models":[{"name":"models/m","supportedGenerationMethods":["generateContent"]},{"name":"models/embed","supportedGenerationMethods":["embedContent"]}]}`
	})
	CheckModels(context.Background(), "status-key-a", []string{"m"})
	a, err := Models(context.Background(), "status-key-a", false)
	require.NoError(t, err)
	require.Equal(t, []CatalogModel{{ID: "m", Status: StatusOK}}, a)
	b, err := Models(context.Background(), "status-key-b", false)
	require.NoError(t, err)
	require.Equal(t, StatusUnknown, b[0].Status)
}

func FuzzParseJSONLines(f *testing.F) {
	f.Add(`["Привет","Пока"]`, 2)
	f.Add("```json\n[\"a\\u200b \",null]\n```", 2)
	f.Add(`[" \u200b"]`, 1)
	f.Fuzz(func(t *testing.T, raw string, n int) {
		lines, err := parseJSONLines(raw, n)
		if err != nil {
			return
		}
		require.Len(t, lines, n)
		for _, l := range lines {
			require.NotEmpty(t, strings.TrimSpace(l))
			require.Equal(t, strings.TrimSpace(l), l)
			require.Equal(t, SanitizeTypography(l), l)
		}
	})
}

func TestSpeakerTagIsNotATimeOfDay(t *testing.T) {
	require.Equal(t, []string{"Встретимся в 10:30", "KiiiKiii: Привет"},
		preserveSpeakerTags([]string{"10:30에 만나", "KiiiKiii: 안녕"}, []string{"Встретимся в 10:30", "Привет"}))
}
