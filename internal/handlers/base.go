package handlers

import (
	"context"
	"gemfactory/internal/config"
	"gemfactory/internal/keyboard"
	"gemfactory/internal/service"
	"gemfactory/internal/telegram"
	"runtime/debug"
	"strings"
	"unicode"

	"log/slog"

	"github.com/mymmrac/telego"
)

type BaseHandler struct {
	Services *service.Services
	Config   *config.Config
	Logger   *slog.Logger
	Keyboard *keyboard.Manager
	TG       *telegram.Client

	// Spawn runs work that outlives an update until the app shuts down and reports false when it no longer accepts any; nil starts a plain goroutine.
	Spawn SpawnFunc
}

type SpawnFunc func(work func(ctx context.Context)) bool

func NewBaseHandler(services *service.Services, config *config.Config, keyboard *keyboard.Manager, logger *slog.Logger, tg *telegram.Client, spawn SpawnFunc) *BaseHandler {
	return &BaseHandler{
		Services: services,
		Config:   config,
		Logger:   logger,
		Keyboard: keyboard,
		TG:       tg,
		Spawn:    spawn,
	}
}

func (h *BaseHandler) background(work func(ctx context.Context)) {
	run := func(ctx context.Context) {
		defer func() {
			if r := recover(); r != nil {
				h.Logger.Error("Background work panicked", slog.Any("panic", r), slog.String("stack", string(debug.Stack())))
			}
		}()
		work(ctx)
	}
	if h.Spawn == nil {
		go run(context.Background())
		return
	}
	if !h.Spawn(run) {
		h.Logger.Info("Background work refused, the app is shutting down")
	}
}

func commandArgs(text string) string {
	i := strings.IndexFunc(text, unicode.IsSpace)
	if i < 0 {
		return ""
	}
	return strings.TrimSpace(text[i:])
}

// IsAdmin matches the learned admin user ID; the username counts only until that ID is known, and nobody is admin while it cannot be read.
func (h *BaseHandler) IsAdmin(ctx context.Context, user *telego.User) bool {
	if user == nil {
		return false
	}
	adminUser := strings.TrimPrefix(h.Config.AdminUsername, "@")
	id, err := h.Services.Settings.AdminIDWithStatus(ctx, adminUser)
	if err != nil {
		h.Logger.Warn("Admin check failed, access denied", slog.Any("error", err))
		return false
	}
	if id != 0 {
		return user.ID == id
	}
	return user.Username != "" && strings.EqualFold(user.Username, adminUser)
}

func (h *BaseHandler) HandleError(ctx context.Context, chatID int64, err error, userMessage string) {
	h.Logger.Error(userMessage, slog.Any("error", err), slog.Int64("chat_id", chatID))
	_ = h.TG.SendMessage(ctx, chatID, "Error: "+userMessage)
}
