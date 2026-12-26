package worker

import (
	"context"
	"errors"
	"time"

	"log/slog"

	"gemfactory/internal/service"
)

const startupDelay = 30 * time.Second

type releaseParser interface {
	ParseReleasesForYears(ctx context.Context, years []int) (int, error)
}

type adminSender interface {
	SendErr(ctx context.Context, text string) error
}

type ReleaseChecker struct {
	releases releaseParser
	logger   *slog.Logger
	interval time.Duration
	notifier adminSender
	loc      *time.Location
	now      func() time.Time
	alerted  bool
}

// NewReleaseChecker creates a checker that picks the scraped years in loc; nil means the local time zone.
func NewReleaseChecker(releases releaseParser, logger *slog.Logger, interval time.Duration, notifier adminSender, loc *time.Location) *ReleaseChecker {
	if loc == nil {
		loc = time.Local
	}
	return &ReleaseChecker{
		releases: releases,
		logger:   logger,
		interval: interval,
		notifier: notifier,
		loc:      loc,
		now:      time.Now,
	}
}

func (w *ReleaseChecker) Start(ctx context.Context) {
	w.logger.Info("Release checker started", slog.Duration("interval", w.interval))
	defer w.logger.Info("Release checker stopped")

	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	startupTimer := time.NewTimer(startupDelay)
	defer startupTimer.Stop()

	for {
		select {
		case <-startupTimer.C:
			w.checkReleases(ctx)
		case <-ticker.C:
			w.checkReleases(ctx)
		case <-ctx.Done():
			return
		}
	}
}

func yearsToCheck(now time.Time) []int {
	years := []int{now.Year()}
	if now.Month() == time.January {
		years = append(years, now.Year()-1)
	}
	if now.Month() >= time.October {
		years = append(years, now.Year()+1)
	}
	return years
}

func (w *ReleaseChecker) checkReleases(ctx context.Context) {
	years := yearsToCheck(w.now().In(w.loc))
	_, err := w.releases.ParseReleasesForYears(ctx, years)
	switch {
	case ctx.Err() != nil:
		return
	case errors.Is(err, service.ErrParseRunning):
		w.logger.Info("Release check skipped, another scrape is running")
		return
	case err != nil:
		w.logger.Error("Failed to check releases", slog.Any("years", years), slog.Any("error", err))
	}
	w.reportHealth(ctx, err)
}

func (w *ReleaseChecker) reportHealth(ctx context.Context, parseErr error) {
	failing := parseErr != nil
	if failing == w.alerted {
		return
	}
	text := "Release parsing has recovered."
	if failing {
		text = "Release parsing is failing.\nError: " + parseErr.Error() + "\nCheck the scraper user agents in the web admin settings."
	}
	if err := w.notifier.SendErr(ctx, text); err != nil {
		w.logger.Warn("Failed to notify the admin", slog.Any("error", err))
		return
	}
	w.alerted = failing
}
