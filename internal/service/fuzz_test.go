package service

import (
	"html"
	"regexp"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"gemfactory/internal/model"
)

var ownTags = regexp.MustCompile(`</?b>|</a>|<a href="[^"<>]*">`)

func FuzzReleaseLineHTMLEscapes(f *testing.F) {
	f.Add(`<b>A&B</b>`, `"><i>`, `https://youtu.be/1"><script>`)
	f.Fuzz(func(t *testing.T, artist, detail, link string) {
		line := ReleaseLine{Date: "02.01", Artist: artist, Detail: detail, MV: link, Spotify: link}.HTML()
		require.NotContains(t, ownTags.ReplaceAllString(line, ""), "<")
		if utf8.ValidString(artist) {
			require.Contains(t, html.UnescapeString(line), artist)
		}
	})
}

func FuzzArtistFind(f *testing.F) {
	for _, seed := range []string{"aespa", "CLASS:y", "Rosé", "ICHILLIN'", "도드리", "LE SSERAFIM"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, name string) {
		name = strings.TrimSpace(name)
		plain := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == ' ' }
		if name == "" || !utf8.ValidString(name) || strings.IndexFunc(name, func(r rune) bool { return !plain(r) }) >= 0 {
			return
		}
		idx := newArtistIndex([]model.Artist{{ArtistID: 1, Name: name}})
		// a name holding a collab word is ambiguous next to a second artist
		for _, word := range strings.Fields(strings.ToLower(name)) {
			if word == "x" || word == "feat" || word == "ft" || word == "with" {
				return
			}
		}
		for _, spelled := range []string{name, " " + name + " ", name + " (JP)", "Someone (" + name + ")", name + " - Title", "Someone x " + name, name + " feat. Someone"} {
			require.NotNil(t, idx.find(spelled), "%q", spelled)
		}
		for _, other := range []string{name + "z", "z" + name} {
			if canonicalName(other) != canonicalName(name) && canonicalName(other) == strings.ToLower(other) {
				require.Nil(t, idx.find(other), "%q is another artist than %q", other, name)
			}
		}
	})
}

// d43b9fd: near matches are other artists, accented letters included.
func TestArtistFindNeedsTheWholeName(t *testing.T) {
	idx := newArtistIndex([]model.Artist{{ArtistID: 1, Name: "ZO"}, {ArtistID: 2, Name: "PLAVE"}})
	for _, other := range []string{"Zoé", "PLAVES", "PLAV", "PLAVO"} {
		require.Nil(t, idx.find(other), other)
	}
}
