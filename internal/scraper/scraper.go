package scraper

import (
	"context"
	"strings"

	"log/slog"
)

// Fetcher parses release calendars from kpopofficial.com.
type Fetcher struct {
	logger     *slog.Logger
	httpClient *HTTPClient
}

// NewFetcher takes userAgents as a function: it is asked before every request, so a changed setting applies at once.
func NewFetcher(userAgents func(context.Context) []string, logger *slog.Logger) *Fetcher {
	return &Fetcher{
		logger:     logger,
		httpClient: NewHTTPClient(userAgents, logger),
	}
}

// ParseUserAgents splits a multiline setting into a non-empty agent list.
func ParseUserAgents(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return out
}
