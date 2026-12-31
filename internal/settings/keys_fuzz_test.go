package settings

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Whatever a stored or env value is, a read yields a value the panel would accept, and reading it again keeps it.
func FuzzResolvedValueIsValid(f *testing.F) {
	for _, v := range []string{"", " 25 ", "3m", "1h2m", "YES", "off", "warp", "# comment\nagent", "-1", "999999999999999999999"} {
		f.Add(v)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		for _, k := range Editable {
			value, ok := k.accept(raw)
			if !ok {
				continue
			}
			checked, err := k.Check(value)
			require.NoError(t, err, k.Name)
			require.Equal(t, value, checked, k.Name)
			again, ok := k.accept(value)
			require.True(t, ok, k.Name)
			require.Equal(t, value, again, k.Name)
		}
	})
}
