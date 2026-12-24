package scraper

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"log/slog"

	"github.com/stretchr/testify/require"
)

func TestHTTPClientFailsOverOn403(t *testing.T) {
	var mu sync.Mutex
	calls := make(map[string]int)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls[r.Header.Get("User-Agent")]++
		mu.Unlock()
		if r.Header.Get("User-Agent") == "ua-bad" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	c := NewHTTPClient(func(context.Context) []string { return []string{"ua-bad", "ua-good"} }, slog.New(slog.DiscardHandler))
	resp, err := c.doRequest(context.Background(), srv.URL)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = resp.Body.Close()

	resp, err = c.doRequest(context.Background(), srv.URL)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = resp.Body.Close()

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, 1, calls["ua-bad"], "blocked agent must not be retried within cooldown")
	require.GreaterOrEqual(t, calls["ua-good"], 1)
}

func TestHTTPClientReadsAgentsBeforeEachRequest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	agents := []string{"ua-old"}
	c := NewHTTPClient(func(context.Context) []string { return agents }, slog.New(slog.DiscardHandler))
	c.pool(context.Background())
	c.markBad("ua-new")
	agents = []string{"ua-new", "ua-two"}
	resp, err := c.doRequest(context.Background(), srv.URL)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = resp.Body.Close()
	require.Equal(t, "ua-new", resp.Request.Header.Get("User-Agent"))
}
