package middleware

import (
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"

	"gemfactory/internal/telegram"

	"log/slog"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"
)

type Debouncer struct {
	mu          sync.Mutex
	lastProcess map[string]time.Time
	lastSweep   time.Time
	interval    time.Duration
}

func NewDebouncer(interval time.Duration) *Debouncer {
	return &Debouncer{lastProcess: map[string]time.Time{}, interval: interval}
}

func (d *Debouncer) ShouldProcess(userID int64, action string) bool {
	key := fmt.Sprintf("%d:%s", userID, action)
	now := time.Now()

	d.mu.Lock()
	defer d.mu.Unlock()
	if last, ok := d.lastProcess[key]; ok && now.Sub(last) < d.interval {
		return false
	}
	if now.Sub(d.lastSweep) >= d.interval {
		maps.DeleteFunc(d.lastProcess, func(_ string, t time.Time) bool { return now.Sub(t) >= d.interval })
		d.lastSweep = now
	}
	d.lastProcess[key] = now
	return true
}

func debounceKey(update telego.Update) (userID int64, key string) {
	switch m, q := update.Message, update.CallbackQuery; {
	case m != nil && m.From != nil && telegram.MessageCommand(m) != "":
		replyTo := 0
		if m.ReplyToMessage != nil {
			replyTo = m.ReplyToMessage.MessageID
		}
		return m.From.ID, fmt.Sprintf("msg:%d:%d:%s", m.Chat.ID, replyTo, strings.Join(strings.Fields(m.Text), " "))
	case q != nil && q.Message != nil:
		return q.From.ID, fmt.Sprintf("cb:%d:%d:%s", q.Message.GetChat().ID, q.Message.GetMessageID(), q.Data)
	case q != nil:
		return q.From.ID, "cb:" + q.Data
	}
	return 0, ""
}

// Debounce drops a command or button press repeated on the same target within the debounce interval.
func Debounce(debouncer *Debouncer, logger *slog.Logger) th.Handler {
	return func(ctx *th.Context, update telego.Update) error {
		if userID, key := debounceKey(update); key != "" && !debouncer.ShouldProcess(userID, key) {
			logger.Debug("Update debounced", slog.Int64("user_id", userID), slog.String("key", key))
			return nil
		}
		return ctx.Next(update)
	}
}
