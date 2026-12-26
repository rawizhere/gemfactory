// Package app coordinates the lifecycle and components of the Telegram bot.
package app

import (
	"context"
	"errors"
	"fmt"
	"gemfactory/internal/config"
	"gemfactory/internal/downloader"
	"gemfactory/internal/handlers"
	"gemfactory/internal/keyboard"
	"gemfactory/internal/notify"
	"gemfactory/internal/service"
	"gemfactory/internal/settings"
	"gemfactory/internal/storage"
	"gemfactory/internal/telegram"
	"gemfactory/internal/web"
	"gemfactory/internal/worker"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"log/slog"
)

// Bot coordinates the lifecycle of all services, workers, and the Telegram client.
type Bot struct {
	logger         *slog.Logger
	db             *storage.Postgres
	telegram       *telegram.Client
	web            *web.Server
	router         *Router
	releaseChecker *worker.ReleaseChecker
	downloads      *downloader.Service
	tasks          *tasks
}

const shutdownTimeout = 15 * time.Second

func NewBot(ctx context.Context, cfg *config.Config, logger *slog.Logger) (*Bot, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config cannot be nil")
	}
	if logger == nil {
		return nil, fmt.Errorf("logger cannot be nil")
	}

	if err := os.MkdirAll(cfg.AppDataDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create app data directory: %w", err)
	}

	db, err := storage.NewPostgres(ctx, cfg.DatabaseURL, logger)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}

	configRepo := storage.NewConfigRepository(db.GetDB())
	provider := settings.New(configRepo)
	if cfg.BotToken == "" {
		cfg.BotToken = provider.Value(ctx, settings.BotToken)
	}

	artistRepo := storage.NewArtistRepository(db.GetDB())
	releaseRepo := storage.NewReleaseRepository(db.GetDB())
	services := service.NewServices(artistRepo, releaseRepo, provider, logger)
	services.Release.SetLocation(cfg.Location())
	tgClient, err := telegram.NewClient(cfg.BotToken, logger)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to create telegram client: %w", err)
	}

	keyboardManager := keyboard.NewManager(tgClient, cfg)

	cookieRepo := storage.NewCookieRepository(db.GetDB())
	downloaderSvc := downloader.NewService(cookieRepo, provider, cfg.AppDataDir, logger)
	if exec.Command("deno", "--version").Run() != nil && exec.Command("node", "--version").Run() != nil {
		logger.Warn("neither deno nor node found in PATH; YouTube downloads may fail (JS runtime required by yt-dlp)")
	}
	warnIfFFmpegMissingLibass(logger)

	work := newDetachedTasks(ctx)
	router := NewRouter(services, cfg, keyboardManager, logger, tgClient, downloaderSvc, work)

	webServer := web.NewServer(cfg.WebPort, logger, web.Deps{
		AppCfg:     cfg,
		BaseCtx:    work.ctx,
		DB:         db,
		Artists:    artistRepo,
		Releases:   releaseRepo,
		Settings:   provider,
		Cookies:    cookieRepo,
		Downloads:  downloaderSvc,
		ReleaseSvc: services.Release,
		ArtistSvc:  services.Artist,
	})

	adminNotifier := notify.NewAdminNotifier(provider, cfg.AdminUsername, tgClient, logger)
	releaseChecker := worker.NewReleaseChecker(services.Release, logger, cfg.ReleaseCheckInterval, adminNotifier, cfg.Location())

	return &Bot{
		logger:         logger,
		db:             db,
		telegram:       tgClient,
		web:            webServer,
		router:         router,
		releaseChecker: releaseChecker,
		downloads:      downloaderSvc,
		tasks:          work,
	}, nil
}

func warnIfFFmpegMissingLibass(logger *slog.Logger) {
	out, err := exec.Command("ffmpeg", "-hide_banner", "-filters").Output()
	if err != nil {
		logger.Warn("ffmpeg not available; clip re-encoding will fail", slog.Any("error", err))
		return
	}
	if !strings.Contains(string(out), " subtitles ") {
		logger.Warn("ffmpeg build has no libass/subtitles filter; /subs commands will fail. Install ffmpeg with libass")
	}
}

// Start runs the background loops and the web server, then polls Telegram until ctx ends or the web server fails.
func (b *Bot) Start(ctx context.Context) error {
	b.logger.Info("Starting bot")

	if err := downloader.EnsureYTDLP(); err != nil {
		b.logger.Warn("yt-dlp unavailable at startup; downloads disabled until next restart", slog.Any("error", err))
	} else {
		downloader.StartYTDLPUpdateLoop(b.tasks.ctx)
	}
	b.downloads.StartCleanupLoop(b.tasks.ctx)
	b.tasks.spawn(b.releaseChecker.Start)

	return pollWhileServing(ctx, b.tasks, b.web.Start, func(ctx context.Context) error {
		return b.telegram.Start(ctx, handlers.BotCommands(), b.router.RegisterRoutes)
	})
}

func pollWhileServing(ctx context.Context, t *tasks, serve func() error, poll func(ctx context.Context) error) error {
	pollCtx, stopPolling := context.WithCancelCause(ctx)
	defer stopPolling(nil)
	t.spawn(func(context.Context) {
		if err := serve(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			stopPolling(fmt.Errorf("web server failed: %w", err))
		}
	})

	err := poll(pollCtx)
	if ctx.Err() != nil {
		return nil
	}
	if cause := context.Cause(pollCtx); cause != nil {
		return cause
	}
	return err
}

// Stop runs after polling has ended: it closes the web server, cancels the remaining work, waits for it and closes the database.
func (b *Bot) Stop() error {
	b.logger.Info("Stopping bot gracefully")

	if err := b.web.Stop(); err != nil {
		b.logger.Warn("Failed to stop web server", slog.Any("error", err))
	}
	b.downloads.Shutdown()
	if b.tasks.stop(shutdownTimeout) {
		b.logger.Info("All background work stopped cleanly")
	} else {
		b.logger.Warn("Shutdown timed out waiting for background work")
	}
	if err := b.db.Close(); err != nil {
		return fmt.Errorf("close database: %w", err)
	}

	b.logger.Info("Bot stopped successfully")
	return nil
}
