package web

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Each bundle holds only lines from the input, and partitioning a bundle again changes nothing.
func FuzzPartitionCookies(f *testing.F) {
	f.Add("# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t0\tA\tB\n#HttpOnly_.google.com\tTRUE\t/\tTRUE\t1\tS\tx\r\n")
	f.Add(".a.co.uk\tTRUE\t/\tTRUE\t0\tA\tB\ncom\tTRUE\t/\tTRUE\t0\tA\tB\n..x.com\tTRUE\t/\tTRUE\t0\tA\tB")
	f.Fuzz(func(t *testing.T, content string) {
		domains, bundles := partitionCookies(content)
		require.Len(t, bundles, len(domains))
		for _, d := range domains {
			require.True(t, validDomain(d), d)
			for _, line := range strings.Split(strings.TrimPrefix(bundles[d], netscapeHeader+"\n"), "\n") {
				require.Contains(t, content, line)
			}
			again, same := partitionCookies(bundles[d])
			require.Equal(t, []string{d}, again)
			require.Equal(t, bundles[d], same[d])
		}
	})
}
