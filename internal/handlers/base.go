package handlers

import (
	"context"
	"gemfactory/internal/config"
	"gemfactory/internal/keyboard"
	"gemfactory/internal/service"
	"gemfactory/internal/telegram"
	"strings"

	"log/slog"

	"github.com/mymmrac/telego"
)

type BaseHandler struct {
	Services *service.Services
	Config   *config.Config
	Logger   *slog.Logger
	Keyboard *keyboard.Manager
	TG       *telegram.Client
}

func NewBaseHandler(services *service.Services, config *config.Config, keyboard *keyboard.Manager, logger *slog.Logger, tg *telegram.Client) *BaseHandler {
	return &BaseHandler{
		Services: services,
		Config:   config,
		Logger:   logger,
		Keyboard: keyboard,
		TG:       tg,
	}
}

// IsAdmin matches the learned admin user ID; the username counts only until that ID is known.
func (h *BaseHandler) IsAdmin(ctx context.Context, user *telego.User) bool {
	if user == nil {
		return false
	}
	adminUser := strings.TrimPrefix(h.Config.AdminUsername, "@")
	if id := h.Services.Settings.AdminID(ctx, adminUser); id != 0 {
		return user.ID == id
	}
	return user.Username != "" && strings.EqualFold(user.Username, adminUser)
}

func (h *BaseHandler) HandleError(ctx context.Context, chatID int64, err error, userMessage string) {
	h.Logger.Error(userMessage, slog.Any("error", err), slog.Int64("chat_id", chatID))
	_ = h.TG.SendMessage(ctx, chatID, "Error: "+userMessage)
}
