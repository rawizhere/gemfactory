package web

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"gemfactory/internal/model"
	"gemfactory/internal/settings"
)

func getSettingsEntries(t *testing.T, s *Server) (string, map[string]struct{ Value, Default string }) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.getSettings(rec, httptest.NewRequest("GET", "/api/settings", nil))
	var body struct {
		Settings []struct{ Key, Value, Default string }
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	out := map[string]struct{ Value, Default string }{}
	for _, e := range body.Settings {
		out[e.Key] = struct{ Value, Default string }{e.Value, e.Default}
	}
	return rec.Body.String(), out
}

func TestSettingsAreRegisteredWithTheBotDefaults(t *testing.T) {
	s, _ := newConfigServer(map[string]string{})
	_, entries := getSettingsEntries(t, s)
	for key, def := range map[string]string{
		"CLIP_MAX_DURATION_SECONDS": "300", "CLIP_MAX_DURATION_HQ_SECONDS": "30", "CLIP_MAX_INTERVALS": "5",
		"GROK_RATE_LIMIT": "3", "GROK_MAX_CHARS": "3000", "GEMINI_THINKING": "default",
	} {
		require.Equal(t, def, entries[key].Default, key)
	}
}

func TestSecretsNeverLeaveThePanelAPI(t *testing.T) {
	s, _ := newConfigServer(map[string]string{"GEMINI_API_KEY": "AIzaSy-very-secret-1234", "YTDLP_PROXY": "socks5://user:hunter2@host:1080"})
	body, _ := getSettingsEntries(t, s)
	require.NotContains(t, body, "very-secret")
	require.NotContains(t, body, "hunter2")
}

func TestUpdateSettingsIsAllOrNothing(t *testing.T) {
	s, cfg := newConfigServer(map[string]string{})
	require.Equal(t, 400, postSettings(s, `{"CLIP_CRF":"25","SUBS_CRF":"99"}`))
	require.Equal(t, 400, postSettings(s, `{"CLIP_CRF":"25","ADMIN_CHAT_ID":"1"}`), "keys outside the panel are refused")
	require.Empty(t, cfg.values)

	require.Equal(t, 200, postSettings(s, `{"CLIP_CRF":"25","SUBS_CRF":"26"}`))
	require.Equal(t, 1, cfg.batches, "one save is one transaction")
}

func TestRequestBodyIsBounded(t *testing.T) {
	cfg := &stubConfigs{values: map[string]string{}}
	srv := NewServer("0", slog.New(slog.DiscardHandler), Deps{Settings: settings.New(cfg)}).server.Handler
	req := httptest.NewRequest("POST", "/api/settings", strings.NewReader(`{"GEMINI_MODEL":"`+strings.Repeat("a", maxBodyBytes)+`"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	require.Equal(t, 400, rec.Code)
	require.Empty(t, cfg.values)
}

// fakeGemini records the last request and answers it with status and body.
func fakeGemini(t *testing.T, status int, body string) (request *string) {
	t.Helper()
	request = new(string)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent, _ := io.ReadAll(r.Body)
		*request = r.URL.Path + " " + r.Header.Get("x-goog-api-key") + " " + string(sent)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv.URL)
	return request
}

func TestTestTranslationUsesUnsavedEdits(t *testing.T) {
	request := fakeGemini(t, 200, `{"candidates":[{"content":{"parts":[{"text":"[\"привет\"]"}]}}]}`)
	s, _ := newConfigServer(map[string]string{"GEMINI_API_KEY": "stored-key", "GEMINI_MODEL": "stored-model", "TRANSLATION_PROMPT": "stored prompt"})
	post := func(body string) string {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/translation/test", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		s.testTranslation(rec, req)
		return rec.Body.String()
	}

	require.Contains(t, post(`{"text":"hi","api_key":"new-key","model":"new-model","thinking":"minimal","prompt":"new prompt"}`), `"ok":true`)
	for _, want := range []string{"new-model:generateContent", " new-key ", "MINIMAL", "new prompt"} {
		require.Contains(t, *request, want)
	}

	require.Contains(t, post(`{"text":"hi","api_key":"stor••••••••-key"}`), `"ok":true`)
	for _, want := range []string{"stored-model:generateContent", " stored-key ", "stored prompt"} {
		require.Contains(t, *request, want)
	}
	require.NotContains(t, *request, "thinkingConfig")
}

func TestTranslationStatusFlagsARejectedKey(t *testing.T) {
	fakeGemini(t, 400, `{"error":{"code":400,"message":"API key not valid","status":"INVALID_ARGUMENT","details":[{"reason":"API_KEY_INVALID"}]}}`)
	s, _ := newConfigServer(map[string]string{"GEMINI_API_KEY": "bad-key"})
	rec := httptest.NewRecorder()
	s.getTranslationConfig(rec, httptest.NewRequest("GET", "/api/translation", nil))
	require.JSONEq(t, `{"key_rejected":true}`, rec.Body.String())
}

func TestCookieDeleteRejectsAnInvalidDomain(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest("DELETE", "/", nil)
	req.SetPathValue("domain", "../etc")
	rec := httptest.NewRecorder()
	s.deleteCookie(rec, req)
	require.Equal(t, 400, rec.Code)
}

func TestGzipHonoursAcceptEncoding(t *testing.T) {
	srv := NewServer("0", slog.New(slog.DiscardHandler), Deps{}).server.Handler
	for header, want := range map[string]string{"gzip": "gzip", "br, GZIP;q=0.5": "gzip", "gzip;q=0": "", "br": "", "": ""} {
		req := httptest.NewRequest("GET", "/static/style.css", nil)
		req.Header.Set("Accept-Encoding", header)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		require.Equal(t, want, rec.Header().Get("Content-Encoding"), "%q", header)
		require.Equal(t, cspHeader, rec.Header().Get("Content-Security-Policy"), "static files carry the headers too")
	}
}

func TestStaticAssets(t *testing.T) {
	srv := NewServer("0", slog.New(slog.DiscardHandler), Deps{}).server.Handler
	get := func(path, rangeHeader string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Range", rangeHeader)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	for path, contentType := range map[string]string{"/": "text/html", "/static/style.css": "text/css", "/static/js/app.js": "text/javascript"} {
		rec := get(path, "")
		require.Equal(t, 200, rec.Code, path)
		require.Contains(t, rec.Header().Get("Content-Type"), contentType, path)
	}
	page := get("/", "").Body.String()
	require.Equal(t, page, get("/", "bytes=0-3").Body.String(), "ranges are ignored: a compressed part would be unreadable")
	for _, path := range []string{"/static/nope.js", "/static/js", "/static/", "/static/%2e%2e/server.go"} {
		require.NotEqual(t, 200, get(path, "").Code, path)
	}
}

func TestListReleasesNamesTheArtist(t *testing.T) {
	s := &Server{Deps: Deps{Releases: stubReleases{releases: []model.Release{
		{ReleaseID: 1, DisplayArtist: "IVE x BTS", Artist: &model.Artist{Name: "IVE"}},
		{ReleaseID: 2, Artist: &model.Artist{Name: "BTS"}},
	}}}}
	rec := httptest.NewRecorder()
	s.listReleases(rec, httptest.NewRequest("GET", "/api/releases", nil))
	require.Contains(t, rec.Body.String(), `"artist":"IVE x BTS"`)
	require.Contains(t, rec.Body.String(), `"artist":"BTS"`)
}

type stubReleases struct {
	model.ReleaseRepository
	releases []model.Release
}

func (s stubReleases) GetAll(context.Context) ([]model.Release, error) { return s.releases, nil }

// The page's CSP forbids inline script and style, and native dialogs were replaced by confirmDialog and toasts.
func TestPanelMarkup(t *testing.T) {
	page, err := fs.ReadFile(staticFS, "static/index.html")
	require.NoError(t, err)
	html := string(page)
	require.Contains(t, html, `<details class="parser-card">`, "the scraper form starts collapsed")
	require.NotRegexp(t, `\sstyle=|\son[a-z]+=|<style`, html)

	for _, control := range regexp.MustCompile(`<(input|select|textarea)\b[^>]*>`).FindAllString(html, -1) {
		if strings.Contains(control, `type="file"`) || strings.Contains(control, `type="checkbox"`) {
			continue // the hidden file picker, and checkboxes wrapped in their label
		}
		if id := regexp.MustCompile(`\sid="([^"]+)"`).FindStringSubmatch(control); id != nil && strings.Contains(html, `for="`+id[1]+`"`) {
			continue
		}
		require.Contains(t, control, "aria-label", control)
	}
	for _, m := range regexp.MustCompile(`(?:aria-controls|aria-labelledby|for)="([^"]+)"`).FindAllStringSubmatch(html, -1) {
		require.Contains(t, html, `id="`+m[1]+`"`, m[0])
	}

	scripts, err := fs.Glob(staticFS, "static/js/*.js")
	require.NoError(t, err)
	require.NotEmpty(t, scripts)
	for _, name := range scripts {
		js, err := fs.ReadFile(staticFS, name)
		require.NoError(t, err)
		require.NotRegexp(t, `(^|[^.\w])(alert|confirm|prompt)\(|innerHTML|'style'|\bstyle:`, string(js), name)
	}
}

func TestEveryEditableSettingHasAControl(t *testing.T) {
	var js strings.Builder
	for _, name := range []string{"static/js/settings.js", "static/js/translation.js"} {
		data, err := fs.ReadFile(staticFS, name)
		require.NoError(t, err)
		js.Write(data)
	}
	for _, k := range settings.Editable {
		require.Contains(t, js.String(), "'"+k.Name+"'", "no panel control for "+k.Name)
	}
}

// The repository returns a nil slice for an empty table, and the panel expects an array.
func TestListArtistsOfAnEmptyTableIsAnArray(t *testing.T) {
	s := &Server{Deps: Deps{Artists: &stubArtists{}}}
	rec := httptest.NewRecorder()
	s.listArtists(rec, httptest.NewRequest("GET", "/api/artists", nil))
	require.JSONEq(t, `[]`, rec.Body.String())
}
