package telegram

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mymmrac/telego/telegoapi"
	"github.com/stretchr/testify/require"
)

type failingCaller struct{ calls int }

func (c *failingCaller) Call(context.Context, string, *telegoapi.RequestData) (*telegoapi.Response, error) {
	c.calls++
	return nil, errors.New("connection reset")
}

func TestRetryCallerSkipsStreams(t *testing.T) {
	for name, tc := range map[string]struct {
		data *telegoapi.RequestData
		want int
	}{
		"json":   {&telegoapi.RequestData{BodyRaw: []byte("{}")}, 2},
		"upload": {&telegoapi.RequestData{BodyStream: strings.NewReader("file")}, 1},
	} {
		next := &failingCaller{}
		_, err := retryCaller{next: next, log: slog.New(slog.DiscardHandler)}.Call(context.Background(), "", tc.data)
		require.Error(t, err)
		require.Equal(t, tc.want, next.calls, name)
	}
}

func TestParseRetryAfter(t *testing.T) {
	require.Equal(t, time.Duration(0), parseRetryAfter(nil))
	require.Equal(t, time.Duration(0), parseRetryAfter(&telegoapi.Response{}))
	require.Equal(t, time.Duration(0), parseRetryAfter(&telegoapi.Response{
		Error: &telegoapi.Error{ErrorCode: http.StatusTooManyRequests},
	}))
	require.Equal(t, 3*time.Second, parseRetryAfter(&telegoapi.Response{
		Error: &telegoapi.Error{
			ErrorCode:  http.StatusTooManyRequests,
			Parameters: &telegoapi.ResponseParameters{RetryAfter: 3},
		},
	}))
}
