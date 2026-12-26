// Package notify delivers admin notifications over Telegram.
package notify

import (
	"context"
	"errors"
	"fmt"
	"html"

	"gemfactory/internal/settings"
	"gemfactory/internal/telegram"

	"log/slog"
)

// ErrAdminUnknown means the admin has not written to the bot yet, so there is no chat to send to.
var ErrAdminUnknown = errors.New("admin chat is unknown")

// AdminNotifier sends messages to the stored admin chat.
type AdminNotifier struct {
	settings      *settings.Provider
	adminUsername string
	tg            *telegram.Client
	logger        *slog.Logger
}

func NewAdminNotifier(p *settings.Provider, adminUsername string, tg *telegram.Client, logger *slog.Logger) *AdminNotifier {
	return &AdminNotifier{
		settings:      p,
		adminUsername: adminUsername,
		tg:            tg,
		logger:        logger,
	}
}

// Send is SendErr for callers that only want failures logged.
func (n *AdminNotifier) Send(ctx context.Context, text string) {
	if n == nil {
		return
	}
	if err := n.SendErr(ctx, text); err != nil {
		n.logger.Warn("Failed to send admin notification", slog.Any("error", err))
	}
}

// SendErr delivers plain text to the chat stored for the configured admin username.
func (n *AdminNotifier) SendErr(ctx context.Context, text string) error {
	if n == nil || n.tg == nil {
		return errors.New("admin notifier is not configured")
	}
	chatID, err := n.settings.AdminIDWithStatus(ctx, n.adminUsername)
	if err != nil {
		return fmt.Errorf("read admin chat: %w", err)
	}
	if chatID == 0 {
		return ErrAdminUnknown
	}
	return n.tg.SendMessage(ctx, chatID, html.EscapeString(text))
}
