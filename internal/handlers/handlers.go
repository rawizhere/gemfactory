package handlers

import (
	"gemfactory/internal/config"
	"gemfactory/internal/downloader"
	"gemfactory/internal/keyboard"
	"gemfactory/internal/service"
	"gemfactory/internal/telegram"

	"log/slog"

	"github.com/mymmrac/telego"
	"github.com/mymmrac/telego/telegoutil"
)

type Handlers struct {
	User  *UserHandlers
	Admin *AdminHandlers
	Clip  *ClipHandlers
	Grok  *GrokHandlers
}

func New(services *service.Services, config *config.Config, keyboard *keyboard.Manager, logger *slog.Logger, tg *telegram.Client, downloads *downloader.Service, spawn SpawnFunc) *Handlers {
	base := &BaseHandler{Services: services, Config: config, Logger: logger, Keyboard: keyboard, TG: tg, Spawn: spawn}

	user := NewUserHandlers(base)
	admin := NewAdminHandlers(base)
	clip := NewClipHandlers(base, downloads, user)
	grok := NewGrokHandlers(base)

	return &Handlers{
		User:  user,
		Admin: admin,
		Clip:  clip,
		Grok:  grok,
	}
}

// BotCommands builds the default and private-chat menus.
func BotCommands() []telego.SetMyCommandsParams {
	shared := []telego.BotCommand{
		{Command: "start", Description: "Start the bot"},
		{Command: "help", Description: "Show help and command usage"},
		{Command: "month", Description: "View releases for a month"},
		{Command: "search", Description: "Search releases by artist"},
		{Command: "artists", Description: "List tracked artists"},
	}
	media := []telego.BotCommand{
		{Command: "clip", Description: "Download a video clip"},
		{Command: "gif", Description: "Save a video clip as a GIF"},
		{Command: "subs", Description: "Download a clip with subtitles"},
		{Command: "mp3", Description: "Extract audio as an MP3"},
	}
	return []telego.SetMyCommandsParams{
		{Commands: shared, Scope: telegoutil.ScopeDefault()},
		{Commands: append(shared, media...), Scope: telegoutil.ScopeAllPrivateChats()},
	}
}
