package notify

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gemfactory/internal/model"
	"gemfactory/internal/settings"
	"gemfactory/internal/telegram"

	"log/slog"

	"github.com/mymmrac/telego"
	"github.com/stretchr/testify/require"
)

type stubConfig struct {
	rows []model.Config
	err  error
}

func (c stubConfig) GetAll(context.Context) ([]model.Config, error)   { return c.rows, c.err }
func (c stubConfig) SetMany(context.Context, map[string]string) error { return nil }

type message struct {
	ChatID int64  `json:"chat_id"`
	Text   string `json:"text"`
}

func newNotifier(t *testing.T, repo stubConfig, apiOK bool) (*AdminNotifier, *[]message) {
	t.Helper()
	var sent []message
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m message
		_ = json.NewDecoder(r.Body).Decode(&m)
		sent = append(sent, m)
		if !apiOK {
			_, _ = w.Write([]byte(`{"ok":false,"error_code":403,"description":"blocked"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":7,"date":1,"chat":{"id":1,"type":"private"}}}`))
	}))
	t.Cleanup(srv.Close)
	logger := slog.New(slog.DiscardHandler)
	tg, err := telegram.NewClient("123456789:"+strings.Repeat("a", 35), logger, telego.WithAPIServer(srv.URL))
	require.NoError(t, err)
	return NewAdminNotifier(settings.New(repo), "@boss", tg, logger), &sent
}

func adminRows(owner string) []model.Config {
	return []model.Config{{Key: "ADMIN_CHAT_ID", Value: "10"}, {Key: "ADMIN_CHAT_OWNER", Value: owner}}
}

func TestSendErrEscapesHTML(t *testing.T) {
	n, sent := newNotifier(t, stubConfig{rows: adminRows("boss")}, true)
	require.NoError(t, n.SendErr(t.Context(), "bad <html> & more"))
	require.Equal(t, []message{{10, "bad &lt;html&gt; &amp; more"}}, *sent)
}

func TestSendErrReportsWhyNothingWasDelivered(t *testing.T) {
	n, sent := newNotifier(t, stubConfig{}, true)
	require.ErrorIs(t, n.SendErr(t.Context(), "x"), ErrAdminUnknown)
	require.Empty(t, *sent)

	n, sent = newNotifier(t, stubConfig{rows: adminRows("previous")}, true)
	require.ErrorIs(t, n.SendErr(t.Context(), "x"), ErrAdminUnknown, "the stored chat belongs to another admin")
	require.Empty(t, *sent)

	dbDown := errors.New("db is down")
	n, sent = newNotifier(t, stubConfig{err: dbDown}, true)
	require.ErrorIs(t, n.SendErr(t.Context(), "x"), dbDown)
	require.Empty(t, *sent)

	n, _ = newNotifier(t, stubConfig{rows: adminRows("boss")}, false)
	require.Error(t, n.SendErr(t.Context(), "x"), "a Telegram refusal must reach the caller")
}

func TestSendNeverPanics(t *testing.T) {
	n := NewAdminNotifier(settings.New(nil), "boss", nil, slog.New(slog.DiscardHandler))
	require.NotPanics(t, func() { n.Send(t.Context(), "test") })
	var none *AdminNotifier
	require.NotPanics(t, func() { none.Send(t.Context(), "test") })
}
