package translate

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/genai"
)

func TestRetryDelay(t *testing.T) {
	withInfo := genai.APIError{Details: []map[string]any{
		{"@type": "type.googleapis.com/google.rpc.QuotaFailure"},
		{"@type": "type.googleapis.com/google.rpc.RetryInfo", "retryDelay": "17s"},
	}}
	require.Equal(t, 17*time.Second, retryDelay(withInfo))
	require.Equal(t, 5*time.Second, retryDelay(genai.APIError{}), "default without RetryInfo")
}

func TestKeyInvalid(t *testing.T) {
	badKey := genai.APIError{Code: 400, Details: []map[string]any{{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": "API_KEY_INVALID"}}}
	require.True(t, keyInvalid(badKey))
	require.True(t, keyInvalid(genai.APIError{Code: 403}))
	require.False(t, keyInvalid(genai.APIError{Code: 400}), "plain 400 is a rejected option, not a bad key")
}

func TestDropOption(t *testing.T) {
	cfg := baseConfig("system", 0.2, "budget0")
	cfg.ResponseMIMEType = "application/json"
	cfg.ResponseSchema = &genai.Schema{Type: genai.TypeArray}

	require.False(t, dropOption(cfg, "unrelated bad request"), "unrelated 400 keeps all options")
	require.NotNil(t, cfg.ThinkingConfig)

	require.True(t, dropOption(cfg, "Invalid argument: safety_settings unsupported"))
	require.Nil(t, cfg.SafetySettings, "named option wins over generic invalid argument")
	require.NotNil(t, cfg.ThinkingConfig)

	require.True(t, dropOption(cfg, "Request contains an invalid argument."))
	require.Nil(t, cfg.ThinkingConfig, "generic invalid argument drops thinking only")
	require.NotNil(t, cfg.ResponseSchema)

	require.True(t, dropOption(cfg, "response_mime_type json schema unsupported"))
	require.Nil(t, cfg.ResponseSchema)
	require.Empty(t, cfg.ResponseMIMEType)

	require.False(t, dropOption(cfg, "thinking schema safety"), "nothing left to drop")
	require.False(t, dropOption(cfg, "Request contains an invalid argument."), "generic fallback does not drop schema or safety")
}

func TestBuildTranslateUserMsg(t *testing.T) {
	msg := buildTranslateUserMsg([]string{"a", "b"}, "ru", "en", "Title")
	require.Contains(t, msg, "JSON array of exactly 2 strings")
	require.Contains(t, msg, "Source language: English (en)")
	require.Contains(t, msg, `Video context / Title: "Title"`)
	require.Contains(t, msg, "1. a\n2. b")
}

func TestPostSendsWholeTextAndKeepsLineBreaks(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates": [{"content": {"parts": [{"text": "<post>\nFirst\n\nSecond\n</post>"}]}}]}`))
	}))
	defer srv.Close()
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv.URL)

	out, err := Post(context.Background(), Config{Key: "test", Model: "m", Prompt: "Target: Russian subtitles", PostPrompt: "Custom post prompt"}, "첫 줄\n\n둘째 줄", "en")
	require.NoError(t, err)
	require.Equal(t, "First\n\nSecond", out)
	require.Contains(t, body, `첫 줄\n\n둘째 줄`)
	require.Contains(t, body, "Custom post prompt")
	require.Contains(t, body, "English")
	require.NotContains(t, body, "Russian", "the subtitle prompt must not leak into posts")
}

func TestPostErrorIncludesRejectedOutput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates": [{"content": {"parts": [{"text": "Odd Youth realmente é formado por 4 saficas e a Kanie"}]}}]}`))
	}))
	defer srv.Close()
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv.URL)

	_, err := Post(context.Background(), Config{Key: "test", Model: "m"}, "Odd Youth realmente é formado por 4 saficas e a Kanie", "ru")
	require.Error(t, err)
	require.Contains(t, err.Error(), "gemini (m): translation is not in ru:")
	require.Contains(t, err.Error(), "Odd Youth realmente")
}

func TestInTargetScript(t *testing.T) {
	require.False(t, inTargetScript("첫 줄\n둘째 줄 #sooyi", "en"))
	require.False(t, inTargetScript("ありがとう", "ru"))
	require.False(t, inTargetScript("Thank you", "ru"))
	require.True(t, inTargetScript("First line #수이 #첫번째태그", "en"))
	require.True(t, inTargetScript("Новый клип aespa WHIPLASH https://youtu.be/abcdefghijk", "ru"))
	require.True(t, inTargetScript("#수이 🫧", "en"), "nothing to translate")
}

func TestUnicodeScriptValidation(t *testing.T) {
	require.True(t, linePassesTarget("Hello world", "안녕하세요", "ko"))
	require.False(t, linePassesTarget("Hello world", "Привет мир", "ko"))

	require.True(t, linePassesTarget("Hello world", "Привіт світ", "uk"))
	require.False(t, linePassesTarget("Hello world", "こんにちは", "uk"))

	require.True(t, linePassesTarget("Hello world", "こんにちは", "ja"))
	require.True(t, linePassesTarget("Hello world", "カタカナ", "ja"))
	require.False(t, linePassesTarget("Hello world", "안녕하세요", "ja"))

	require.True(t, linePassesTarget("Hello world", "你好世界", "zh"))
	require.False(t, linePassesTarget("Hello world", "こんにちは", "zh"))

	require.True(t, linePassesTarget("Hello world", "Привет мир", "ru"))
	require.False(t, linePassesTarget("Hello world", "Hello there", "ru"))
}

func TestCatalogCacheKeyedByAPIKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("x-goog-api-key")
		if key == "" {
			key = r.URL.Query().Get("key")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"models":[{"name":"models/model-%s","displayName":"Model %s","inputTokenLimit":1024,"supportedGenerationMethods":["generateContent"]}]}`, key, key)
	}))
	defer srv.Close()
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv.URL)

	keyA := "test-catalog-key-a"
	keyB := "test-catalog-key-b"

	modelsA, err := Models(context.Background(), keyA, true)
	require.NoError(t, err)
	require.Len(t, modelsA, 1)
	require.Equal(t, "model-"+keyA, modelsA[0].ID)

	modelsB, err := Models(context.Background(), keyB, false)
	require.NoError(t, err)
	require.Len(t, modelsB, 1)
	require.Equal(t, "model-"+keyB, modelsB[0].ID)

	modelsACached, err := Models(context.Background(), keyA, false)
	require.NoError(t, err)
	require.Len(t, modelsACached, 1)
	require.Equal(t, "model-"+keyA, modelsACached[0].ID)
}

func TestCheckModelsBoundedWorkers(t *testing.T) {
	var inFlight atomic.Int32
	var maxSeen atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			prev := maxSeen.Load()
			if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		inFlight.Add(-1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`))
	}))
	defer srv.Close()
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv.URL)

	ids := make([]string, 20)
	for i := range ids {
		ids[i] = fmt.Sprintf("m-%d", i)
	}
	res := CheckModels(context.Background(), "test-bounded-key", ids)
	require.Len(t, res, len(ids))
	for _, st := range res {
		require.Equal(t, StatusOK, st.Status)
	}
	require.LessOrEqual(t, int(maxSeen.Load()), cap(modelCheckSem))
	require.Greater(t, int(maxSeen.Load()), 1)
}

func TestTranslateOverallTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv.URL)

	start := time.Now()
	_, err := Translate(context.Background(), Config{
		Key:     "test-timeout-key",
		Model:   "m",
		Timeout: 100 * time.Millisecond,
	}, []string{"Hello"}, "ru", "en", "Title")
	require.Error(t, err)
	require.Less(t, time.Since(start), time.Second)
}
