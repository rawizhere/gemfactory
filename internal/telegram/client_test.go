package telegram

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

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
