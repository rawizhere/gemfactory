package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"log/slog"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"
	"github.com/stretchr/testify/require"

	"gemfactory/internal/telegram"
)

func chain(t *testing.T, middlewares ...th.Handler) (run func(telego.Update), handled, answered *atomic.Int32) {
	t.Helper()
	handled, answered = &atomic.Int32{}, &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if path.Base(r.URL.Path) == "answerCallbackQuery" {
			answered.Add(1)
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	t.Cleanup(srv.Close)
	bot, err := telego.NewBot("123456789:"+strings.Repeat("a", 35), telego.WithAPIServer(srv.URL), telego.WithDiscardLogger())
	require.NoError(t, err)

	bh, err := th.NewBotHandler(bot, make(chan telego.Update))
	require.NoError(t, err)
	bh.Use(middlewares...)
	bh.Handle(func(*th.Context, telego.Update) error { handled.Add(1); return nil })
	return func(u telego.Update) { require.NoError(t, bh.BaseGroup().HandleUpdate(t.Context(), bot, u)) }, handled, answered
}

func command(chatID int64, text string, replyTo int) telego.Update {
	name, _, _ := strings.Cut(text, " ")
	m := &telego.Message{
		From:     &telego.User{ID: 1},
		Chat:     telego.Chat{ID: chatID, Type: telego.ChatTypePrivate},
		Text:     text,
		Entities: []telego.MessageEntity{{Type: telego.EntityTypeBotCommand, Length: len(name)}},
	}
	if replyTo > 0 {
		m.ReplyToMessage = &telego.Message{MessageID: replyTo}
	}
	return telego.Update{Message: m}
}

func press(messageID int) telego.Update {
	return telego.Update{CallbackQuery: &telego.CallbackQuery{
		ID: "1", From: telego.User{ID: 1}, Data: "month_may",
		Message: &telego.Message{MessageID: messageID, Date: 1, Chat: telego.Chat{ID: 1}},
	}}
}

func TestDebounceComparesTheWholeCommand(t *testing.T) {
	run, handled, _ := chain(t, Debounce(NewDebouncer(time.Minute), slog.New(slog.DiscardHandler)))
	for _, tt := range []struct {
		name   string
		update telego.Update
		pass   bool
	}{
		{"first", command(1, "/clip a 1 2", 0), true},
		{"repeat", command(1, "/clip  a 1 2", 0), false},
		{"other arguments", command(1, "/clip b 1 2", 0), true},
		{"other chat", command(2, "/clip a 1 2", 0), true},
		{"other reply target", command(1, "/clip a 1 2", 9), true},
		{"button", press(5), true},
		{"button repeat", press(5), false},
		{"same button on another message", press(6), true},
	} {
		before := handled.Load()
		run(tt.update)
		require.Equal(t, tt.pass, handled.Load() > before, tt.name)
	}
}

func TestDroppedCallbackIsStillAnswered(t *testing.T) {
	run, handled, answered := chain(t, Handlers(slog.New(slog.DiscardHandler))...)
	run(press(5))
	run(press(5))
	require.EqualValues(t, 1, handled.Load())
	require.EqualValues(t, 2, answered.Load())
}

func TestHandlerAnswerReplacesTheEmptyOne(t *testing.T) {
	texts := make(chan string, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body telego.AnswerCallbackQueryParams
		_ = json.NewDecoder(r.Body).Decode(&body)
		texts <- body.Text
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	t.Cleanup(srv.Close)
	logger := slog.New(slog.DiscardHandler)
	tg, err := telegram.NewClient("123456789:"+strings.Repeat("a", 35), logger, telego.WithAPIServer(srv.URL))
	require.NoError(t, err)

	run, _, fallback := chain(t, AnswerCallbacks(logger), func(ctx *th.Context, u telego.Update) error {
		return tg.AnswerCallbackQuery(ctx, u.CallbackQuery.ID, "Saved", false)
	})
	run(press(5))
	require.Equal(t, "Saved", <-texts)
	require.Empty(t, texts)
	require.Zero(t, fallback.Load(), "the middleware must not answer again")
}

func TestGroupChatterDoesNotSpendTheQuota(t *testing.T) {
	run, handled, _ := chain(t, RateLimit(NewLimiter(), 1, time.Minute))
	group := telego.Chat{ID: -1, Type: telego.ChatTypeSupergroup}
	for range 5 {
		run(telego.Update{Message: &telego.Message{From: &telego.User{ID: 1}, Chat: group, Text: "hello"}})
	}
	require.EqualValues(t, 5, handled.Load())

	cmd := command(-1, "/month", 0)
	cmd.Message.Chat = group
	run(cmd)
	require.EqualValues(t, 6, handled.Load(), "the first command must still fit the quota")
	run(cmd)
	require.EqualValues(t, 6, handled.Load())
}

func TestPrivateMessagesSpendTheQuota(t *testing.T) {
	run, handled, _ := chain(t, RateLimit(NewLimiter(), 1, time.Minute))
	private := telego.Chat{ID: 1, Type: telego.ChatTypePrivate}
	for range 3 {
		run(telego.Update{Message: &telego.Message{From: &telego.User{ID: 1}, Chat: private, Text: "https://youtu.be/x"}})
	}
	require.EqualValues(t, 1, handled.Load())
}
