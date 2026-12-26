package storage

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
)

func TestRetryRunsEveryAttempt(t *testing.T) {
	down := errors.New("db down")
	calls := 0
	err := retry(t.Context(), 10, time.Microsecond, time.Millisecond, func(int) error { calls++; return down })
	require.ErrorIs(t, err, down)
	require.Equal(t, 10, calls)

	calls = 0
	require.NoError(t, retry(t.Context(), 10, time.Microsecond, time.Millisecond, func(attempt int) error {
		calls++
		if attempt < 4 {
			return down
		}
		return nil
	}))
	require.Equal(t, 4, calls)
}

func TestRetryStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	calls := 0
	err := retry(ctx, 10, time.Hour, time.Hour, func(int) error { calls++; cancel(); return errors.New("db down") })
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, calls)
}

func TestDebugHookLogsNoValues(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	debugQueryHook{logger: logger}.AfterQuery(t.Context(), &bun.QueryEvent{
		Query: "INSERT INTO config VALUES ('GEMINI_API_KEY', 'top-secret')", StartTime: time.Now(), Err: errors.New("boom"),
	})
	require.NotContains(t, buf.String(), "top-secret")
	require.Contains(t, buf.String(), "operation=INSERT")
	require.Contains(t, buf.String(), "boom")
}

func TestEscapeLike(t *testing.T) {
	require.Equal(t, `100\% \_x\\y`, escapeLike(`100% _x\y`))
}
