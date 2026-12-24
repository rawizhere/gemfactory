package translate

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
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
	cfg := baseConfig("system", 0.2)
	cfg.ResponseMIMEType = "application/json"
	cfg.ResponseSchema = &genai.Schema{Type: genai.TypeArray}

	require.True(t, dropOption(cfg))
	require.Nil(t, cfg.ThinkingConfig, "thinking is dropped first")
	require.NotNil(t, cfg.ResponseSchema)

	require.True(t, dropOption(cfg))
	require.Nil(t, cfg.ResponseSchema)
	require.Empty(t, cfg.ResponseMIMEType)

	require.True(t, dropOption(cfg))
	require.Nil(t, cfg.SafetySettings)

	require.False(t, dropOption(cfg), "nothing left to drop")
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

	out, err := Post(context.Background(), Config{Key: "test", Model: "m", Prompt: "Target: Russian subtitles"}, "첫 줄\n\n둘째 줄", "en")
	require.NoError(t, err)
	require.Equal(t, "First\n\nSecond", out)
	require.Contains(t, body, `첫 줄\n\n둘째 줄`)
	require.Contains(t, body, "English")
	require.NotContains(t, body, "Russian", "the subtitle prompt must not leak into posts")
}

func TestInTargetScript(t *testing.T) {
	require.False(t, inTargetScript("첫 줄\n둘째 줄 #sooyi", "en"))
	require.False(t, inTargetScript("ありがとう", "ru"))
	require.False(t, inTargetScript("Thank you", "ru"))
	require.True(t, inTargetScript("First line #수이 #첫번째태그", "en"))
	require.True(t, inTargetScript("Новый клип aespa WHIPLASH https://youtu.be/abcdefghijk", "ru"))
	require.True(t, inTargetScript("#수이 🫧", "en"), "nothing to translate")
}
