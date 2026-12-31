package scraper

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func FuzzFindDateInString(f *testing.F) {
	f.Add("Release Date: march 5 2024 · 6 PM KST")
	f.Add("September\u00a028,2026: Pre-release")
	f.Fuzz(func(t *testing.T, text string) {
		d := findDateInString(text)
		if d == "" {
			return
		}
		require.Equal(t, d, findDateInString(d), "the result is already normal")
		if parsed, err := time.Parse("January 2, 2006", d); err == nil {
			require.Contains(t, strings.ToLower(text), strings.ToLower(parsed.Month().String()))
		}
	})
}

// Every release from any post has a title, a link back and a clean title track.
func FuzzParsePost(f *testing.F) {
	f.Add("A – B (2026)", `<table><tr><td>Release Date</td><td>May 24, 2026</td></tr><tr><td>Title Track</td><td>“x”, “y”</td></tr></table>`)
	f.Add("A Pre-release – B", `<div><div><div class="gspb_text">Release Date</div></div><div><span class="gspb_meta_value">May 1, 2026</span><div class="gspb_text">May 2, 2026:<br>Album Release</div></div></div>`)
	f.Fuzz(func(t *testing.T, title, content string) {
		post := AlbumPost{Link: "https://x/1", Title: albumTitle{title}, Content: albumContent{content}}
		for _, r := range parsePost(post) {
			require.NotEmpty(t, strings.TrimSpace(r.Title))
			require.Equal(t, post.Link, r.SourceURL)
			require.Equal(t, r.Artist, cleanArtistName(r.Artist))
		}
	})
}
