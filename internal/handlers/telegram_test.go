package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"log/slog"

	"github.com/mymmrac/telego"
	"github.com/stretchr/testify/require"

	"gemfactory/internal/config"
	"gemfactory/internal/downloader"
	"gemfactory/internal/model"
	"gemfactory/internal/service"
	"gemfactory/internal/settings"
	"gemfactory/internal/telegram"
)

// fakeAPI is a Telegram Bot API server that records the text of every message sent or edited.
type fakeAPI struct {
	mu    sync.Mutex
	texts []string
}

func (f *fakeAPI) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.texts...)
}

type memConfig map[string]string

func (m memConfig) Get(context.Context, string) (*model.Config, error) { return nil, nil }

func (m memConfig) GetAll(context.Context) ([]model.Config, error) {
	var out []model.Config
	for k, v := range m {
		out = append(out, model.Config{Key: k, Value: v})
	}
	return out, nil
}

func (m memConfig) Set(_ context.Context, key, value string) error {
	m[key] = value
	return nil
}

func newTestBase(t *testing.T, cfg memConfig) (*BaseHandler, *fakeAPI) {
	t.Helper()
	api := &fakeAPI{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		api.mu.Lock()
		api.texts = append(api.texts, body.Text)
		api.mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":7,"date":1,"chat":{"id":1,"type":"private"}}}`))
	}))
	t.Cleanup(srv.Close)

	logger := slog.New(slog.DiscardHandler)
	tg, err := telegram.NewClient("123456789:"+strings.Repeat("a", 35), logger, telego.WithAPIServer(srv.URL))
	require.NoError(t, err)
	return &BaseHandler{
		Services: &service.Services{Settings: settings.New(cfg)},
		Config:   &config.Config{AdminUsername: "boss"},
		Logger:   logger,
		TG:       tg,
	}, api
}

func privateMessage(text string) *telego.Message {
	return &telego.Message{MessageID: 5, Text: text, Chat: telego.Chat{ID: 1, Type: telego.ChatTypePrivate}}
}

func TestOnErrorEscapesHTML(t *testing.T) {
	base, api := newTestBase(t, memConfig{})
	h := NewClipHandlers(base, nil, nil)
	req := downloader.ClipRequest{URL: "https://youtu.be/X56FLo6qslE"}

	h.newCallbacks(1, 7, false, &downloader.ParsedCommand{}, req, 0).OnError("yt-dlp: <none> & more")
	require.Equal(t, []string{"yt-dlp: &lt;none&gt; &amp; more"}, api.sent())
}

func TestMaxIntervalsPerMessage(t *testing.T) {
	const url = "https://youtu.be/X56FLo6qslE"
	base, api := newTestBase(t, memConfig{"CLIP_MAX_INTERVALS": "2"})
	h := NewClipHandlers(base, nil, nil)
	want := []string{"Error: 3 clips requested, maximum is 2 per message"}

	h.Clip(context.Background(), privateMessage("/clip "+url+" 0:01 0:02 0:03 0:04 0:05 0:06"))
	require.Equal(t, want, api.sent())

	h.Implicit(context.Background(), privateMessage(url+" 0:01 0:02 0:03 0:04 0:05 0:06"))
	require.Equal(t, append(want, want...), api.sent())

	require.False(t, h.tooManyClips(context.Background(), 1, 2))
}

func TestIsAdmin(t *testing.T) {
	ctx := context.Background()
	boss, impostor := &telego.User{ID: 10, Username: "Boss"}, &telego.User{ID: 20, Username: "boss"}

	base, _ := newTestBase(t, memConfig{"ADMIN_CHAT_ID": "10"})
	require.True(t, base.IsAdmin(ctx, impostor), "username counts until the ID is confirmed for it")
	require.False(t, base.IsAdmin(ctx, &telego.User{ID: 10, Username: "other"}))
	require.False(t, base.IsAdmin(ctx, nil))

	base, _ = newTestBase(t, memConfig{"ADMIN_CHAT_ID": "10", "ADMIN_CHAT_OWNER": "boss"})
	require.True(t, base.IsAdmin(ctx, boss))
	require.True(t, base.IsAdmin(ctx, &telego.User{ID: 10}), "same account without a username")
	require.False(t, base.IsAdmin(ctx, impostor))

	base, _ = newTestBase(t, memConfig{"ADMIN_CHAT_ID": "10", "ADMIN_CHAT_OWNER": "previous"})
	require.True(t, base.IsAdmin(ctx, impostor), "a changed ADMIN_USERNAME starts over")
	require.False(t, base.IsAdmin(ctx, &telego.User{ID: 10, Username: "previous"}))
}

func TestMetricsRequiresAdmin(t *testing.T) {
	base, api := newTestBase(t, memConfig{})
	NewAdminHandlers(base).Metrics(context.Background(), &telego.Message{From: &telego.User{ID: 3, Username: "guest"}})
	require.Empty(t, api.sent())
}

func TestParseRejectsUnknownMonth(t *testing.T) {
	base, api := newTestBase(t, memConfig{})
	m := privateMessage("/parse foo")
	m.From = &telego.User{ID: 10, Username: "boss"}
	NewAdminHandlers(base).Parse(context.Background(), m)
	require.Equal(t, []string{"Usage: /parse [month] [year] or /parse [year]"}, api.sent())
}
