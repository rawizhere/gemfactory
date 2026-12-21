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
	post := func(body string) int {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("POST", "/api/parse", strings.NewReader(body)))
		return rec.Code
	}

	require.Equal(t, 400, post(`{"month":"foo","year":2026}`))
	require.Equal(t, 400, post(`{"month":"`+strings.Repeat("a", maxBodyBytes)+`"}`), "body over the limit")

	first := make(chan int)
	go func() { first <- post(`{"month":"march","year":2026}`) }()
	<-artists.entered
	require.Equal(t, 409, post(`{"month":"all","year":2026}`))
	close(artists.release)
	require.Equal(t, 502, <-first)
}
