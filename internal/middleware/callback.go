package middleware

import (
	"log/slog"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"
)

// AnswerCallbacks acknowledges every button press at once, so the button stops spinning even when the update is dropped later.
func AnswerCallbacks(logger *slog.Logger) th.Handler {
	return func(ctx *th.Context, update telego.Update) error {
		if q := update.CallbackQuery; q != nil {
			if err := ctx.Bot().AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{CallbackQueryID: q.ID}); err != nil {
				logger.Warn("Failed to answer callback query", slog.Any("error", err))
			}
		}
		return ctx.Next(update)
	}
}
