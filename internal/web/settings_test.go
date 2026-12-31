package web

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"log/slog"
	"maps"

	"github.com/stretchr/testify/require"

	"gemfactory/internal/model"
	"gemfactory/internal/settings"
)

type stubConfigs struct {
	values  map[string]string
	batches int
}

func (s *stubConfigs) GetAll(_ context.Context) ([]model.Config, error) {
	out := make([]model.Config, 0, len(s.values))
	for k, v := range s.values {
		out = append(out, model.Config{Key: k, Value: v})
	}
	return out, nil
}

func (s *stubConfigs) SetMany(_ context.Context, values map[string]string) error {
	s.batches++
	maps.Copy(s.values, values)
	return nil
}

func newConfigServer(values map[string]string) (*Server, *stubConfigs) {
	cfg := &stubConfigs{values: values}
	return &Server{logger: slog.New(slog.DiscardHandler), Deps: Deps{Settings: settings.New(cfg)}}, cfg
}

func postSettings(s *Server, body string) int {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/settings", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	s.updateSettings(rec, req)
	return rec.Code
}

func TestSettingsDescribeTheirRules(t *testing.T) {
	s, _ := newConfigServer(map[string]string{})
	rec := httptest.NewRecorder()
	s.getSettings(rec, httptest.NewRequest("GET", "/api/settings", nil))
	var body struct {
		Settings []struct {
			Key      string
			Min, Max *int
			Options  []string
		}
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	found := 0
	for _, e := range body.Settings {
		switch e.Key {
		case "YTDLP_RETRIES":
			found++
			require.Equal(t, []int{0, 10}, []int{*e.Min, *e.Max})
		case "YTDLP_CDN_STRATEGY":
			found++
			require.Nil(t, e.Min)
			require.Equal(t, []string{"fallback_first", "primary_first", "off"}, e.Options)
		}
	}
	require.Equal(t, 2, found)
}

func TestUpdateSettingsClearsValues(t *testing.T) {
	s, cfg := newConfigServer(map[string]string{"GEMINI_API_KEY": "AIzaSysecret", "CLIP_CRF": "25"})

	require.Equal(t, 200, postSettings(s, `{"GEMINI_API_KEY":"AIzaSy••••••••cret"}`), "echoed mask")
	require.Equal(t, "AIzaSysecret", cfg.values["GEMINI_API_KEY"], "echoed mask keeps the key")

	require.Equal(t, 200, postSettings(s, `{"GEMINI_API_KEY":"","CLIP_CRF":""}`))
	require.Empty(t, cfg.values["GEMINI_API_KEY"], "empty removes the key")
	require.Empty(t, cfg.values["CLIP_CRF"], "empty reverts to default despite validation")

	require.Equal(t, 400, postSettings(s, `{"CLIP_CRF":"99"}`), "non-empty values are still validated")
}
