package middleware

import (
	"time"

	"log/slog"

	th "github.com/mymmrac/telego/telegohandler"
)

// Handlers returns the telegohandler middleware chain, applied in registration order:
func Handlers(logger *slog.Logger) []th.Handler {
	return []th.Handler{
		th.PanicRecovery(),
		th.Timeout(60 * time.Second),
		Logging(logger),
		AnswerCallbacks(logger),
		Debounce(NewDebouncer(time.Second), logger),
		RateLimit(NewLimiter(), 10, time.Minute),
	}
}
