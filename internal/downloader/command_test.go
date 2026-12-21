package downloader

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCommandKillsChildrenOnTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := command(ctx, "sh", "-c", "sleep 20 & wait").CombinedOutput()
	require.Error(t, err)
	require.Less(t, time.Since(start), 5*time.Second, "a surviving child keeps the output pipe open")
}
