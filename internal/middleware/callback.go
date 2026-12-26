package middleware

import (
	"context"
	"log/slog"
	"time"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"

	"gemfactory/internal/telegram"
)

const callbackAnswerTimeout = 5 * time.Second

// AnswerCallbacks sends an empty answer to every button press the handlers left unanswered, so the button stops spinning even when the update is dropped.
func AnswerCallbacks(logger *slog.Logger) th.Handler {
	return func(ctx *th.Context, update telego.Update) error {
		q := update.CallbackQuery
		if q == nil {
			return ctx.Next(update)
		}
		tracked, answered := telegram.TrackCallbackAnswer(ctx.Context())
		defer func() {
			if answered.Load() {
				return
			}
			answerCtx, cancel := context.WithTimeout(context.WithoutCancel(tracked), callbackAnswerTimeout)
			defer cancel()
			if err := ctx.Bot().AnswerCallbackQuery(answerCtx, &telego.AnswerCallbackQueryParams{CallbackQueryID: q.ID}); err != nil {
				logger.Warn("Failed to answer callback query", slog.Any("error", err))
			}
		}()
		return ctx.WithContext(tracked).Next(update)
	}
}
