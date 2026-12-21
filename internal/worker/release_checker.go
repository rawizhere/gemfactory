package worker

import (
	"context"
	"errors"
	"strconv"
	"time"

	"log/slog"

	"gemfactory/internal/notify"
	"gemfactory/internal/service"
)

type ReleaseChecker struct {
	releaseService *service.ReleaseService
	logger         *slog.Logger
	interval       time.Duration
	notifier       *notify.AdminNotifier
	alerted        bool
}

func NewReleaseChecker(releaseService *service.ReleaseService, logger *slog.Logger, initialInterval time.Duration, notifier *notify.AdminNotifier) *ReleaseChecker {
	return &ReleaseChecker{
		releaseService: releaseService,
		logger:         logger,
		interval:       initialInterval,
		notifier:       notifier,
	}
}

func (w *ReleaseChecker) Start(ctx context.Context) {
	w.logger.Info("Release checker started", slog.Duration("interval", w.interval))

	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	startupTimer := time.NewTimer(30 * time.Second)
	defer startupTimer.Stop()

	select {
	case <-startupTimer.C:
		w.checkReleases(ctx)
	case <-ctx.Done():
		return
	}

	for {
		select {
		case <-ticker.C:
			w.checkReleases(ctx)
		case <-ctx.Done():
			w.logger.Info("Release checker stopped")
			return
		}
	}
}

func (w *ReleaseChecker) checkReleases(ctx context.Context) {
	now := time.Now()
	years := []int{now.Year()}
	if now.Month() == time.January {
		years = append(years, now.Year()-1) // late backfills
	}
	if now.Month() >= time.October {
		years = append(years, now.Year()+1) // early comebacks
	}

	var parseErr error
	for _, year := range years {
		_, err := w.releaseService.ParseReleasesForYear(ctx, strconv.Itoa(year))
		if errors.Is(err, service.ErrParseRunning) {
			w.logger.Info("Release check skipped, another scrape is running")
			return
		}
		if err != nil {
			w.logger.Error("Failed to check releases", slog.Int("year", year), slog.Any("error", err))
			if parseErr == nil {
				parseErr = err
			}
		}
	}

	w.reportHealth(ctx, parseErr)
}

// reportHealth notifies the admin once when parsing breaks and once when it recovers.
func (w *ReleaseChecker) reportHealth(ctx context.Context, parseErr error) {
	if parseErr != nil {
		if w.alerted {
			w.logger.Warn("Release parsing still failing", slog.Any("error", parseErr))
			return
		}
		w.alerted = true
		w.notifier.Send(ctx, "Release parsing is failing.\nError: "+parseErr.Error()+"\nCheck the scraper user agents in the web admin settings.")
		return
	}
	if w.alerted {
		w.alerted = false
		w.notifier.Send(ctx, "Release parsing has recovered.")
	}
}
