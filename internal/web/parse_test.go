package web

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"log/slog"

	"github.com/stretchr/testify/require"

	"gemfactory/internal/model"
	"gemfactory/internal/service"
)

// blockingArtists holds the first scrape inside GetActive until release is closed.
type blockingArtists struct {
	model.ArtistRepository
	entered, release chan struct{}
}

func (b *blockingArtists) GetActive(context.Context) ([]model.Artist, error) {
	close(b.entered)
	<-b.release
	return nil, context.Canceled
}

func TestRunParser(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	artists := &blockingArtists{entered: make(chan struct{}), release: make(chan struct{})}
	svc := service.NewServices(artists, nil, nil, logger)
	srv := NewServer("0", logger, Deps{ReleaseSvc: svc.Release}).server.Handler
	var last string
	post := func(body string) int {
		rec := httptest.NewRecorder()
		defer func() { last = rec.Body.String() }()
		req := httptest.NewRequest("POST", "/api/parse", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		srv.ServeHTTP(rec, req)
		return rec.Code
	}

	require.Equal(t, 400, post(`{"month":"foo","year":2026}`))
	require.Equal(t, 400, post(`{"month":"march","year":1999}`), "year below minimum")
	require.Equal(t, 400, post(`{"month":"march","year":2999}`), "year above maximum")
	require.Equal(t, 400, post(`{"month":"march","year":-1}`), "negative year")
	require.Equal(t, 400, post(`{"month":"`+strings.Repeat("a", maxBodyBytes)+`"}`), "body over the limit")

	first := make(chan int)
	go func() { first <- post(`{"month":"march","year":2026}`) }()
	<-artists.entered
	require.Equal(t, 409, post(`{"month":"all","year":2026}`))
	close(artists.release)
	require.Equal(t, 502, <-first)
	require.Contains(t, last, "parser failed after saving 0 releases", "the panel shows what was saved")
}
