// Package app handles command and callback routing for incoming Telegram updates.
package app

import (
	"context"
	"strings"
	"unicode"

	"log/slog"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"

	"gemfactory/internal/config"
	"gemfactory/internal/downloader"
	"gemfactory/internal/handlers"
	"gemfactory/internal/keyboard"
	"gemfactory/internal/middleware"
	"gemfactory/internal/service"
	"gemfactory/internal/telegram"
)

// Router dispatches telegram updates to handler methods through middleware.
type Router struct {
	handlers *handlers.Handlers
	config   *config.Config
	services *service.Services
	logger   *slog.Logger
	tasks    *tasks
}

func NewRouter(services *service.Services, config *config.Config, keyboard *keyboard.Manager, logger *slog.Logger, tg *telegram.Client, downloads *downloader.Service, tasks *tasks) *Router {
	return &Router{
		handlers: handlers.New(services, config, keyboard, logger, tg, downloads, tasks.spawn),
		config:   config,
		services: services,
		logger:   logger,
		tasks:    tasks,
	}
}

// RegisterRoutes wires command and callback handlers; only the first matching route runs.
// Handlers added via Use must call ctx.Next(update), otherwise the chain stops silently.
func (r *Router) RegisterRoutes(bh *th.BotHandler) {
	bh.Use(r.trackUpdate())
	bh.Use(middleware.Handlers(r.logger)...)
	bh.Use(r.rememberAdmin())

	h := r.handlers
	for command, handle := range map[string]func(context.Context, *telego.Message){
		"start":         h.User.Start,
		"month":         h.User.Month,
		"search":        h.User.Search,
		"artists":       h.User.Artists,
		"metrics":       h.Admin.Metrics,
		"admin":         h.Admin.Admin,
		"add_artist":    h.Admin.AddArtist,
		"remove_artist": h.Admin.RemoveArtist,
		"export":        h.Admin.Export,
		"parse":         h.Admin.Parse,
		"clip":          h.Clip.Clip,
		"gif":           h.Clip.Gif,
		"subs":          h.Clip.Subs,
		"mp3":           h.Clip.MP3,
		"help":          h.Clip.Help,
	} {
		bh.HandleMessage(func(ctx *th.Context, m telego.Message) error { handle(ctx, &m); return nil }, th.CommandEqual(command))
	}

	// Registered after the commands, so they win.
	bh.Handle(r.handleGrok, th.AnyMessage())
	bh.Handle(r.handleLinks, th.AnyMessage())

	kb := h.User.Keyboard
	callbackRoutes := []struct {
		predicate th.Predicate
		handler   th.CallbackQueryHandler
	}{
		{th.CallbackDataPrefix("month_"), func(ctx *th.Context, q telego.CallbackQuery) error {
			return h.User.HandleMonthCallback(ctx, &q)
		}},
		{th.CallbackDataEqual("show_all_months"), func(ctx *th.Context, q telego.CallbackQuery) error {
			return kb.HandleAllMonthsCallback(ctx, &q)
		}},
		{th.CallbackDataEqual("back_to_main"), func(ctx *th.Context, q telego.CallbackQuery) error {
			return kb.HandleMainCallback(ctx, &q)
		}},
	}
	for _, route := range callbackRoutes {
		bh.HandleCallbackQuery(route.handler, route.predicate)
	}

	bh.HandleWidgetQuery(func(ctx *th.Context, q telego.WidgetQuery) error {
		h.Clip.HandleWidgetQuery(ctx, &q)
		return nil
	})
}

// trackUpdate makes shutdown cancel the handler of an update and wait for it.
func (r *Router) trackUpdate() th.Handler {
	return func(ctx *th.Context, update telego.Update) error {
		if !r.tasks.begin() {
			return nil
		}
		defer r.tasks.wg.Done()
		ctx, cancel := ctx.WithCancel()
		defer cancel()
		defer context.AfterFunc(r.tasks.ctx, cancel)()
		return ctx.Next(update)
	}
}

// handleGrok answers @grok replies and passes every other message on.
func (r *Router) handleGrok(ctx *th.Context, update telego.Update) error {
	mode, question, ok := detectGrokMode(update.Message)
	if !ok {
		return ctx.Next(update)
	}
	r.handlers.Grok.Run(ctx, update.Message, mode, question)
	return nil
}

// handleLinks starts downloads from private messages without a command: links with timecodes first, then a bare link.
func (r *Router) handleLinks(ctx *th.Context, update telego.Update) error {
	m := update.Message
	if m.Chat.Type != telego.ChatTypePrivate || telegram.MessageCommand(m) != "" {
		return ctx.Next(update)
	}
	if reqs := downloader.DetectImplicitClips(m.Text); reqs != nil {
		r.handlers.Clip.Implicit(ctx, m, reqs)
		return nil
	}
	if u := downloader.ExtractFirstURL(m.Text); u != "" {
		r.handlers.Clip.DirectLink(ctx, m, u)
		return nil
	}
	return ctx.Next(update)
}

// rememberAdmin stores the admin user ID from the first private admin message, then continues the chain.
func (r *Router) rememberAdmin() th.Handler {
	return func(ctx *th.Context, update telego.Update) error {
		m := update.Message
		if m == nil || m.From == nil || m.From.Username == "" || m.Chat.Type != "private" {
			return ctx.Next(update)
		}
		admin := strings.TrimPrefix(r.config.AdminUsername, "@")
		if !strings.EqualFold(m.From.Username, admin) {
			return ctx.Next(update)
		}
		p := r.services.Settings
		switch id, err := p.AdminIDWithStatus(ctx, admin); {
		case err != nil:
			// Without the stored ID anyone holding the username could enroll.
			r.logger.Warn("Failed to read the stored admin", slog.Any("error", err))
		case id == 0:
			if err := p.SetAdminIdentity(ctx, m.From.ID, admin); err != nil {
				r.logger.Warn("Failed to store admin chat id", slog.Any("error", err))
			}
		case id != m.From.ID:
			r.logger.Warn("Admin username is used by another account, access denied",
				slog.Int64("user_id", m.From.ID), slog.Int64("admin_id", id))
		}
		return ctx.Next(update)
	}
}

// grokPunct separates words in an @grok command; each byte maps to one space, so offsets are kept.
var grokPunct = strings.NewReplacer(",", " ", ":", " ", "?", " ", "!", " ", ";", " ")

// detectGrokMode matches an @grok reply against the known commands; factcheck is tested first.
// A bare "@grok" is a factcheck. question is the user's text after the command.
func detectGrokMode(m *telego.Message) (mode handlers.GrokMode, question string, ok bool) {
	if m == nil || m.ReplyToMessage == nil || m.Text == "" {
		return handlers.GrokMode{}, "", false
	}
	words, ends := splitWords(grokPunct.Replace(m.Text), 4)
	if len(words) == 0 || words[0] != "@grok" {
		return handlers.GrokMode{}, "", false
	}
	rest := func(n int) string {
		return strings.TrimSpace(strings.TrimLeft(m.Text[ends[n-1]:], " ,:;?!"))
	}

	switch {
	case len(words) == 1:
		return handlers.GrokFactCheck, "", true
	case len(words) >= 3 && words[1] == "это" && words[2] == "правда":
		return handlers.GrokFactCheck, rest(3), true
	case len(words) >= 4 && words[1] == "is" && words[2] == "this" && words[3] == "true":
		return handlers.GrokFactCheck, rest(4), true
	case strings.HasPrefix(words[1], "переска"),
		words[1] == "retell", words[1] == "summarize", words[1] == "summary", words[1] == "tldr":
		return handlers.GrokRetell, rest(2), true
	case strings.HasPrefix(words[1], "мнен"),
		words[1] == "opinion", words[1] == "thoughts", words[1] == "think", words[1] == "take":
		return handlers.GrokOpinion, rest(2), true
	}

	return handlers.GrokMode{}, "", false
}

// splitWords returns up to limit lowercased whitespace-separated words of s and the byte offset after each.
func splitWords(s string, limit int) (words []string, ends []int) {
	off := 0
	for len(words) < limit {
		trimmed := strings.TrimLeftFunc(s[off:], unicode.IsSpace)
		off = len(s) - len(trimmed)
		if trimmed == "" {
			break
		}
		n := strings.IndexFunc(trimmed, unicode.IsSpace)
		if n < 0 {
			n = len(trimmed)
		}
		words = append(words, strings.ToLower(trimmed[:n]))
		off += n
		ends = append(ends, off)
	}
	return words, ends
}
