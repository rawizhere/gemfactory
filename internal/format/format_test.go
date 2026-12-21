package format

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTruncate(t *testing.T) {
	require.Equal(t, "abc", Truncate("abc", 3, "..."))
	require.Equal(t, "ab...", Truncate("abc", 2, "..."))
	require.Equal(t, "оши...", Truncate("ошибка", 7, "..."), "does not split a two-byte rune")
	require.Equal(t, "...", Truncate("한", 1, "..."))
}
