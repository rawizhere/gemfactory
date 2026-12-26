package web

import (
	"compress/gzip"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSecurityHeaders(t *testing.T) {
	srv := NewServer("0", slog.New(slog.DiscardHandler), Deps{}).server.Handler
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, cspHeader, rec.Header().Get("Content-Security-Policy"))
	require.Equal(t, "DENY", rec.Header().Get("X-Frame-Options"))
	require.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
	require.Equal(t, "strict-origin-when-cross-origin", rec.Header().Get("Referrer-Policy"))
	require.Equal(t, "same-origin-allow-popups", rec.Header().Get("Cross-Origin-Opener-Policy"))
	require.Equal(t, "same-origin", rec.Header().Get("Cross-Origin-Resource-Policy"))
	require.Equal(t, "camera=(), geolocation=(), microphone=()", rec.Header().Get("Permissions-Policy"))
}

func TestCrossOriginProtection(t *testing.T) {
	srv := NewServer("0", slog.New(slog.DiscardHandler), Deps{}).server.Handler
	req := httptest.NewRequest(http.MethodPost, "/api/settings", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()

	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code)
}

func TestDecodeJSONRequiresContentType(t *testing.T) {
	srv := NewServer("0", slog.New(slog.DiscardHandler), Deps{}).server.Handler
	req := httptest.NewRequest(http.MethodPost, "/api/settings", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()

	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnsupportedMediaType, rec.Code)
}

func TestWriteJSONErrorStatusPreservesHeaders(t *testing.T) {
	rec := httptest.NewRecorder()
	writeJSON(rec, http.StatusServiceUnavailable, map[string]string{"status": "unhealthy"})

	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	require.Equal(t, "no-store, no-cache, must-revalidate", rec.Header().Get("Cache-Control"))
	require.JSONEq(t, `{"status":"unhealthy"}`, rec.Body.String())
}

func TestStaticETagAnd304(t *testing.T) {
	srv := NewServer("0", slog.New(slog.DiscardHandler), Deps{}).server.Handler

	for _, path := range []string{"/", "/static/style.css"} {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, path)
		etag := rec.Header().Get("ETag")
		require.NotEmpty(t, etag, path)
		require.Equal(t, "no-cache", rec.Header().Get("Cache-Control"), path)

		rec304 := httptest.NewRecorder()
		req304 := httptest.NewRequest(http.MethodGet, path, nil)
		req304.Header.Set("If-None-Match", etag)
		req304.Header.Set("Accept-Encoding", "gzip")
		srv.ServeHTTP(rec304, req304)
		require.Equal(t, http.StatusNotModified, rec304.Code, path)
		require.Empty(t, rec304.Body.Len(), path)
		require.Empty(t, rec304.Header().Get("Content-Encoding"), path)
	}
}

func TestGzipMiddleware(t *testing.T) {
	srv := NewServer("0", slog.New(slog.DiscardHandler), Deps{}).server.Handler
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()

	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "gzip", rec.Header().Get("Content-Encoding"))
	require.Contains(t, rec.Header().Values("Vary"), "Accept-Encoding")

	zr, err := gzip.NewReader(rec.Body)
	require.NoError(t, err)
	defer func() { _ = zr.Close() }()
	body, err := io.ReadAll(zr)
	require.NoError(t, err)
	require.JSONEq(t, `{"status":"healthy"}`, string(body))
}

func TestImportArtistsJSONRejectsUnknownGender(t *testing.T) {
	s := &Server{logger: slog.New(slog.DiscardHandler)}
	req := httptest.NewRequest(http.MethodPost, "/api/artists/import-json", strings.NewReader(`{"unknown":["IVE"]}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	s.importArtistsJSON(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
}
