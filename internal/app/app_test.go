package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"log/slog"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"
	"github.com/stretchr/testify/require"

	"gemfactory/internal/config"
	"gemfactory/internal/keyboard"
	"gemfactory/internal/model"
	"gemfactory/internal/service"
	"gemfactory/internal/settings"
	"gemfactory/internal/telegram"
)

type memConfig struct {
	mu   sync.Mutex
	rows map[string]string
	err  error
}

func (c *memConfig) GetAll(context.Context) ([]model.Config, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []model.Config
	for k, v := range c.rows {
		out = append(out, model.Config{Key: k, Value: v})
	}
	return out, c.err
}

func (c *memConfig) Set(_ context.Context, key, value string) error {
	return c.SetMany(context.Background(), map[string]string{key: value})
}

func (c *memConfig) SetMany(_ context.Context, values map[string]string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, v := range values {
		c.rows[k] = v
	}
	return nil
}

// testRouter runs updates through the real routes and returns the texts the bot sent.
func testRouter(t *testing.T, repo *memConfig) (run func(telego.Update), texts func() []string, work *tasks) {
	t.Helper()
	var mu sync.Mutex
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Text != "" {
			mu.Lock()
			sent = append(sent, body.Text)
			mu.Unlock()
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":7,"date":1,"chat":{"id":1,"type":"private"}}}`))
	}))
	t.Cleanup(srv.Close)

	logger := slog.New(slog.DiscardHandler)
	token := "123456789:" + strings.Repeat("a", 35)
	tg, err := telegram.NewClient(token, logger, telego.WithAPIServer(srv.URL))
	require.NoError(t, err)
	bot, err := telego.NewBot(token, telego.WithAPIServer(srv.URL), telego.WithDiscardLogger())
	require.NoError(t, err)

	cfg := &config.Config{AdminUsername: "@boss", Timezone: "UTC"}
	work = newTasks(t.Context())
	services := &service.Services{Settings: settings.New(repo)}
	router := NewRouter(services, cfg, keyboard.NewManager(tg, cfg), logger, tg, nil, work)
	bh, err := th.NewBotHandler(bot, make(chan telego.Update))
	require.NoError(t, err)
	router.RegisterRoutes(bh)

	run = func(u telego.Update) { require.NoError(t, bh.BaseGroup().HandleUpdate(context.Background(), bot, u)) }
	texts = func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), sent...)
	}
	return run, texts, work
}

func fromBoss(text string) telego.Update {
	m := &telego.Message{MessageID: 5, Text: text, From: &telego.User{ID: 10, Username: "Boss"}, Chat: telego.Chat{ID: 1, Type: telego.ChatTypePrivate}}
	if strings.HasPrefix(text, "/") {
		name, _, _ := strings.Cut(text, " ")
		m.Entities = []telego.MessageEntity{{Type: telego.EntityTypeBotCommand, Length: len(name)}}
	}
	return telego.Update{Message: m}
}

func TestRoutes(t *testing.T) {
	const url = "https://www.youtube.com/watch?v=mJ2yfsz1Tto"
	for _, tt := range []struct{ name, text, want string }{
		{"command", "/start", "Welcome!"},
		{"general help", "/help", "Commands:"},
		{"topic help", "/help /mp3", "Extract audio track"},
		{"command wins over its link", "/start " + url, "Welcome!"},
		{"link with timecodes", url + " 0:01 0:02 0:03 0:04", "2 clips requested"},
		{"bare link", url, "To cut a clip"},
		{"ordinary text", "hello", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			run, texts, _ := testRouter(t, &memConfig{rows: map[string]string{"CLIP_MAX_INTERVALS": "1"}})
			run(fromBoss(tt.text))
			if tt.want == "" {
				require.Empty(t, texts())
				return
			}
			require.Len(t, texts(), 1)
			require.Contains(t, texts()[0], tt.want)
		})
	}
}

func TestLinksInGroupsAreIgnored(t *testing.T) {
	run, texts, _ := testRouter(t, &memConfig{rows: map[string]string{}})
	u := fromBoss("https://www.youtube.com/watch?v=mJ2yfsz1Tto")
	u.Message.Chat.Type = telego.ChatTypeSupergroup
	run(u)
	require.Empty(t, texts())
}

func TestRememberAdminStoresBothKeys(t *testing.T) {
	repo := &memConfig{rows: map[string]string{}}
	run, _, _ := testRouter(t, repo)
	run(fromBoss("hello"))
	require.Equal(t, map[string]string{"ADMIN_CHAT_ID": "10", "ADMIN_CHAT_OWNER": "boss"}, repo.rows)

	impostor := fromBoss("hello")
	impostor.Message.From.ID = 20
	run(impostor)
	require.Equal(t, "10", repo.rows["ADMIN_CHAT_ID"])
}

func TestRememberAdminDoesNotEnrollWithoutTheDatabase(t *testing.T) {
	repo := &memConfig{rows: map[string]string{}, err: errors.New("db is down")}
	run, _, _ := testRouter(t, repo)
	run(fromBoss("hello"))
	require.Empty(t, repo.rows)
}

func TestUpdatesAreDroppedAfterStop(t *testing.T) {
	run, texts, work := testRouter(t, &memConfig{rows: map[string]string{}})
	require.True(t, work.stop(time.Second))
	run(fromBoss("/start"))
	require.Empty(t, texts())
}

func TestTasksStopCancelsAndWaits(t *testing.T) {
	parent, cancelParent := context.WithCancel(t.Context())
	work := newTasks(parent)
	finished := false
	require.True(t, work.spawn(func(ctx context.Context) {
		<-ctx.Done()
		finished = true
	}))
	cancelParent()
	require.NoError(t, work.ctx.Err(), "only stop ends the work")

	require.True(t, work.stop(time.Second))
	require.True(t, finished)
	require.False(t, work.spawn(func(context.Context) { t.Error("must not run") }))
}

func TestTasksStopGivesUpAfterTheTimeout(t *testing.T) {
	work := newTasks(t.Context())
	release := make(chan struct{})
	defer close(release)
	work.spawn(func(context.Context) { <-release })
	require.False(t, work.stop(10*time.Millisecond))
}

func TestPollWhileServing(t *testing.T) {
	waitForEnd := func(ctx context.Context) error { <-ctx.Done(); return nil }
	bindErr := errors.New("address already in use")

	err := pollWhileServing(t.Context(), newTasks(t.Context()), func() error { return bindErr }, waitForEnd)
	require.ErrorIs(t, err, bindErr)

	pollErr := errors.New("bad token")
	closed := func() error { return http.ErrServerClosed }
	err = pollWhileServing(t.Context(), newTasks(t.Context()), closed, func(context.Context) error { return pollErr })
	require.ErrorIs(t, err, pollErr)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.NoError(t, pollWhileServing(ctx, newTasks(t.Context()), closed, waitForEnd))
}
