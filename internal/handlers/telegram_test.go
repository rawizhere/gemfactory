package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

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

// fakeAPI is a Telegram Bot API server that records the method and text of every call.
type fakeAPI struct {
	mu      sync.Mutex
	texts   []string
	methods []string
	bodies  []string
	failing map[string]bool
}

// fail makes every later call of method return an error.
func (f *fakeAPI) fail(method string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failing == nil {
		f.failing = map[string]bool{}
	}
	f.failing[method] = true
}

func (f *fakeAPI) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, m := range f.methods {
		if m == method {
			n++
		}
	}
	return n
}

func (f *fakeAPI) called(method string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.methods, method)
}

func (f *fakeAPI) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.texts...)
}

type memConfig map[string]string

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
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		method := path.Base(r.URL.Path)
		api.mu.Lock()
		api.texts = append(api.texts, body.Text)
		api.methods = append(api.methods, method)
		api.bodies = append(api.bodies, string(raw))
		failing := api.failing[method]
		api.mu.Unlock()
		if failing {
			_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"refused"}`))
			return
		}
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

func TestCardFailEscapesHTML(t *testing.T) {
	base, api := newTestBase(t, memConfig{})
	card := &clipCard{h: NewClipHandlers(base, nil, nil), chatID: 1, statusID: 7}
	card.Fail("yt-dlp: <none> & more")
	require.Equal(t, []string{"yt-dlp: &lt;none&gt; &amp; more"}, api.sent())
}

func TestCardEditsOnlyWhenTextChanges(t *testing.T) {
	base, api := newTestBase(t, memConfig{})
	req := downloader.ClipRequest{URL: "https://youtu.be/X56FLo6qslE", Start: "0:01", End: "0:05"}
	card := NewClipHandlers(base, nil, nil).newCard(context.Background(), 1, req, 5)
	require.Equal(t, 7, card.statusID)

	state := downloader.JobState{Stage: downloader.StageMetadata, Title: "Song"}
	card.Update(state)
	card.Update(state)
	require.Len(t, api.sent(), 2, "the card itself and one edit")
	require.Contains(t, api.sent()[1], "Song")
}

func TestMaxIntervalsPerMessage(t *testing.T) {
	const url = "https://youtu.be/X56FLo6qslE"
	base, api := newTestBase(t, memConfig{"CLIP_MAX_INTERVALS": "2"})
	h := NewClipHandlers(base, nil, nil)
	want := []string{"Error: 3 clips requested, maximum is 2 per message"}

	h.Clip(context.Background(), privateMessage("/clip "+url+" 0:01 0:02 0:03 0:04 0:05 0:06"))
	require.Equal(t, want, api.sent())

	msg := privateMessage(url + " 0:01 0:02 0:03 0:04 0:05 0:06")
	h.Implicit(context.Background(), msg, downloader.DetectImplicitClips(msg.Text))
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

func TestOnlyPlainXLinkTranslatesCaption(t *testing.T) {
	const url = "https://x.com/u/status/42"
	const notice = "translate the caption"
	t.Setenv("GEMINI_API_KEY", "")

	for text, wantNotice := range map[string]bool{
		url + " ru":            true,
		url:                    false,
		url + " ru nodesc":     false,
		"/clip " + url + " ru": false,
	} {
		t.Run(text, func(t *testing.T) {
			base, api := newTestBase(t, memConfig{})
			dir := t.TempDir()
			post := filepath.Join(dir, "downloads", "youtube", "tw_42")
			require.NoError(t, os.MkdirAll(post, 0755))
			require.NoError(t, os.WriteFile(filepath.Join(post, "tw_42_1.jpg"), []byte("img"), 0644))
			require.NoError(t, os.WriteFile(filepath.Join(post, "tw_42_post.json"),
				[]byte(`{"title":"원문","caption":"<b>원문</b>","tweet_text":"원문","items":[{"name":"tw_42_1.jpg"}]}`), 0644))
			h := NewClipHandlers(base, downloader.NewService(nil, base.Services.Settings, dir, base.Logger), nil)

			// A handler context ends when the handler returns; the job must go on.
			ctx, cancel := context.WithCancel(context.Background())
			if msg := privateMessage(text); strings.HasPrefix(text, "/clip") {
				h.Clip(ctx, msg)
			} else {
				h.DirectLink(ctx, msg, url)
			}
			cancel()

			require.Eventually(t, func() bool { return api.called("deleteMessage") }, 5*time.Second, 5*time.Millisecond)
			require.True(t, api.called("sendPhoto"))
			require.Equal(t, wantNotice, strings.Contains(strings.Join(api.sent(), "\n"), notice))
		})
	}
}
