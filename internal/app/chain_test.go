package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"log/slog"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"
	"github.com/stretchr/testify/require"

	"gemfactory/internal/config"
	"gemfactory/internal/middleware"
	"gemfactory/internal/service"
	"gemfactory/internal/settings"
)

// A middleware that returns without ctx.Next silently kills the update, so every one must pass each update shape on.
func TestEveryMiddlewarePassesEveryUpdateOn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	t.Cleanup(srv.Close)
	bot, err := telego.NewBot("123456789:"+strings.Repeat("a", 35), telego.WithAPIServer(srv.URL), telego.WithDiscardLogger())
	require.NoError(t, err)

	logger := slog.New(slog.DiscardHandler)
	router := &Router{
		config:   &config.Config{AdminUsername: "boss"},
		services: &service.Services{Settings: settings.New(&memConfig{rows: map[string]string{}})},
		logger:   logger,
		tasks:    newDetachedTasks(t.Context()),
	}
	middlewares := func() []th.Handler {
		return append([]th.Handler{router.trackUpdate(), router.rememberAdmin()}, middleware.Handlers(logger)...)
	}

	private := telego.Chat{ID: 1, Type: telego.ChatTypePrivate}
	group := telego.Chat{ID: -1, Type: telego.ChatTypeSupergroup}
	command := []telego.MessageEntity{{Type: telego.EntityTypeBotCommand, Length: 5}}
	user := &telego.User{ID: 1, Username: "boss"}
	updates := map[string]telego.Update{
		"empty":                    {},
		"command":                  {Message: &telego.Message{From: user, Chat: private, Text: "/help", Entities: command}},
		"command without a sender": {Message: &telego.Message{Chat: private, Text: "/help", Entities: command}},
		"text without a username":  {Message: &telego.Message{From: &telego.User{ID: 2}, Chat: private, Text: "hi"}},
		"text from another user":   {Message: &telego.Message{From: &telego.User{ID: 3, Username: "guest"}, Chat: private, Text: "hi"}},
		"group chatter":            {Message: &telego.Message{From: user, Chat: group, Text: "hi"}},
		"button":                   {CallbackQuery: &telego.CallbackQuery{ID: "1", From: *user, Data: "x", Message: &telego.Message{Date: 1, Chat: private}}},
		"inline button":            {CallbackQuery: &telego.CallbackQuery{ID: "2", From: *user, Data: "x"}},
		"widget":                   {WidgetQuery: &telego.WidgetQuery{ID: "1"}},
	}

	for i := range middlewares() {
		for name, update := range updates {
			bh, err := th.NewBotHandler(bot, make(chan telego.Update))
			require.NoError(t, err)
			bh.Use(middlewares()[i])
			passed := false
			bh.Handle(func(*th.Context, telego.Update) error { passed = true; return nil })
			require.NoError(t, bh.BaseGroup().HandleUpdate(t.Context(), bot, update))
			require.True(t, passed, "middleware %d dropped %q", i, name)
		}
	}
}
