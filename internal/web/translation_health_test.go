package web

import (
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGetTranslationConfigKeyRejected(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")
	s := &Server{logger: slog.New(slog.DiscardHandler)}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/translation", nil)
	s.getTranslationConfig(rec, req)
	require.Equal(t, 200, rec.Code)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, false, resp["key_rejected"])
}

func TestMaskKey(t *testing.T) {
	require.Equal(t, "", maskKey(""))
	require.Equal(t, "••••••••", maskKey("12345678"))
	require.Equal(t, "••••••••", maskKey("123456789"))
	require.Equal(t, "••••••••", maskKey("1234567890"))
	require.Equal(t, "••••••••", maskKey("123456789012"))
	require.Equal(t, "AIza••••••••wxyz", maskKey("AIzaSySecretKey1234wxyz"))
}
