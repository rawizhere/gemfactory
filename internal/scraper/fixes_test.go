package scraper

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func requestsFor(t *testing.T, run func(f *Fetcher)) (seen []url.Values) {
	t.Helper()
	f := newTestFetcher(nil)
	full := fullPage(t)
	f.httpClient.client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		seen = append(seen, r.URL.Query())
		body := full
		if r.URL.Query().Get("page") != "1" {
			body = "[]"
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	run(f)
	return seen
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func drain(t *testing.T, releases func(func(Release, error) bool)) {
	t.Helper()
	for _, err := range releases {
		require.NoError(t, err)
	}
}

// a837c68: pages for old releases are published months late, so no publication upper bound may hide them.
func TestOldPeriodsIncludeBackfilledPages(t *testing.T) {
	for name, run := range map[string]func(f *Fetcher){
		"month": func(f *Fetcher) { drain(t, f.ParseMonth(t.Context(), "october", "2025")) },
		"year":  func(f *Fetcher) { drain(t, f.ParseYear(t.Context(), "2025")) },
	} {
		for _, q := range requestsFor(t, run) {
			require.False(t, q.Has("before"), name)
		}
	}
}

// 5d57f79 and c8e511c: pages appear well before the release date.
func TestPublicationLookback(t *testing.T) {
	month := requestsFor(t, func(f *Fetcher) { drain(t, f.ParseMonth(t.Context(), "march", "2026")) })
	require.Equal(t, "2025-12-31T00:00:00Z", month[0].Get("after"), "60 days before the month")
	year := requestsFor(t, func(f *Fetcher) { drain(t, f.ParseYear(t.Context(), "2026")) })
	require.Equal(t, "2025-10-03T00:00:00Z", year[0].Get("after"), "90 days before the year")
}

// cf8e1fe: the edge cache serves a stale copy of a repeated URL.
func TestEveryRunBustsTheEdgeCache(t *testing.T) {
	start := time.Now().Unix()
	seen := requestsFor(t, func(f *Fetcher) { drain(t, f.ParseYear(t.Context(), "2026")) })
	require.Len(t, seen, 2)
	require.Equal(t, seen[0].Get("_"), seen[1].Get("_"), "one value per run")
	require.GreaterOrEqual(t, seen[0].Get("_"), strconv.FormatInt(start, 10))
}

type timeout struct{}

func (timeout) Error() string   { return "timeout" }
func (timeout) Timeout() bool   { return true }
func (timeout) Temporary() bool { return true }

// 7dfd1d4: a cold cache is slow, the second request hits the warm one.
func TestTimedOutRequestIsRetriedOnce(t *testing.T) {
	require.Equal(t, time.Minute, NewHTTPClient(nil, nil).client.Timeout)
	for failures, ok := range map[int]bool{1: true, 2: false} {
		calls := 0
		f := newTestFetcher(nil)
		f.httpClient.client.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
			calls++
			if calls <= failures {
				return nil, timeout{}
			}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("[]"))}, nil
		})
		var err error
		for _, err = range f.ParseYear(context.Background(), "2026") {
		}
		require.Equal(t, ok, err == nil, "%d timeouts: %v", failures, err)
		require.Equal(t, 2, calls)
	}
}
