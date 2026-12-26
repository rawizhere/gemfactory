package scraper

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"log/slog"

	"github.com/stretchr/testify/require"
)

type pageServer func(page string) (status int, body string)

func (s pageServer) RoundTrip(r *http.Request) (*http.Response, error) {
	status, body := s(r.URL.Query().Get("page"))
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func newTestFetcher(s pageServer) *Fetcher {
	f := NewFetcher(func(context.Context) []string { return []string{"ua"} }, slog.New(slog.DiscardHandler))
	f.httpClient.client.Transport = s
	f.httpClient.delay = 0
	return f
}

func fullPage(t *testing.T) string {
	posts := make([]AlbumPost, albumsPerPage)
	for i := range posts {
		posts[i] = AlbumPost{
			Link:    fmt.Sprintf("https://kpopofficial.com/album/%d", i),
			Title:   albumTitle{Rendered: "Artist – Album"},
			Content: albumContent{Rendered: "<p>May 24, 2026</p>"},
		}
	}
	raw, err := json.Marshal(posts)
	require.NoError(t, err)
	return string(raw)
}

func TestAlbumPagesEndOnlyOnInvalidPageNumber(t *testing.T) {
	full := fullPage(t)
	collect := func(s pageServer) (n int, err error) {
		for posts, err := range newTestFetcher(s).httpClient.AlbumPages(t.Context(), time.Time{}, time.Time{}) {
			if err != nil {
				return n, err
			}
			n += len(posts)
		}
		return n, nil
	}

	n, err := collect(func(page string) (int, string) {
		if page == "1" {
			return http.StatusOK, full
		}
		return http.StatusBadRequest, `{"code":"rest_post_invalid_page_number"}`
	})
	require.NoError(t, err)
	require.Equal(t, albumsPerPage, n)

	_, err = collect(func(string) (int, string) { return http.StatusBadRequest, `{"code":"rest_invalid_param"}` })
	require.ErrorContains(t, err, "rest_invalid_param")
	_, err = collect(func(string) (int, string) { return http.StatusBadGateway, `<html>` })
	require.ErrorContains(t, err, "502")
}

func TestAlbumPagesAreFetchedOnDemand(t *testing.T) {
	full, requests := fullPage(t), 0
	f := newTestFetcher(func(string) (int, string) { requests++; return http.StatusOK, full })
	for _, err := range f.ParseYear(t.Context(), "2026") {
		require.NoError(t, err)
		require.Equal(t, 1, requests, "the first page is parsed before the second is requested")
		break
	}
	require.Equal(t, 1, requests)
}

func TestParseYieldsCancellation(t *testing.T) {
	full := fullPage(t)
	f := newTestFetcher(func(string) (int, string) { return http.StatusOK, full })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var last error
	for _, err := range f.ParseYear(ctx, "2026") {
		cancel()
		last = err
	}
	require.ErrorIs(t, last, context.Canceled)
}
