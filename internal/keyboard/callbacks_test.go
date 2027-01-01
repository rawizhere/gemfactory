package keyboard

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"log/slog"

	"github.com/mymmrac/telego"
	"github.com/stretchr/testify/require"

	"gemfactory/internal/config"
	"gemfactory/internal/telegram"
)

func data(rows [][]telego.InlineKeyboardButton) (out []string) {
	for _, row := range rows {
		for _, b := range row {
			out = append(out, b.CallbackData)
		}
	}
	return out
}

func TestCallbacksSwapTheKeyboard(t *testing.T) {
	var sent struct {
		MessageID   int                         `json:"message_id"`
		ReplyMarkup telego.InlineKeyboardMarkup `json:"reply_markup"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&sent)
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":3,"date":1,"chat":{"id":1,"type":"private"}}}`)
	}))
	t.Cleanup(srv.Close)
	tg, err := telegram.NewClient("123456789:"+strings.Repeat("a", 35), slog.New(slog.DiscardHandler), telego.WithAPIServer(srv.URL))
	require.NoError(t, err)
	k := NewManager(tg, &config.Config{Timezone: "UTC"})
	press := &telego.CallbackQuery{Message: &telego.Message{MessageID: 3, Date: 1, Chat: telego.Chat{ID: 1}}}

	require.NoError(t, k.HandleAllMonthsCallback(t.Context(), press))
	require.Equal(t, 3, sent.MessageID)
	all := data(sent.ReplyMarkup.InlineKeyboard)
	require.Len(t, all, 13)
	require.Equal(t, []string{"month_december", "back_to_main"}, all[11:])

	require.NoError(t, k.HandleMainCallback(t.Context(), press))
	now := time.Now().UTC()
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	var want []string
	for _, offset := range []int{-1, 0, 1} {
		want = append(want, "month_"+strings.ToLower(first.AddDate(0, offset, 0).Month().String()))
	}
	require.Equal(t, append(want, "show_all_months"), data(sent.ReplyMarkup.InlineKeyboard))

	require.Error(t, k.HandleMainCallback(t.Context(), &telego.CallbackQuery{}))
	require.Error(t, k.HandleAllMonthsCallback(t.Context(), &telego.CallbackQuery{}))
}

func TestAllMonthsJanuaryInDecemberIsThisYear(t *testing.T) {
	december := data(allMonths(time.Date(2026, time.December, 31, 0, 0, 0, 0, time.UTC)).InlineKeyboard)
	require.Equal(t, []string{"month_january-2026", "month_february"}, december[:2])
	november := data(allMonths(time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC)).InlineKeyboard)
	require.Equal(t, "month_january", november[0])
}
