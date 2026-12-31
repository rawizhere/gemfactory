package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"gemfactory/internal/model"
)

func TestReleaseLineHTML(t *testing.T) {
	release := &model.Release{
		Artist: &model.Artist{
			Name: ("TWICE"),
		},
		AlbumName:  ("With YOU-th"),
		TitleTrack: ("ONE SPARK"),
		MV:         ("https://youtube.com/watch?v=123"),
		Spotify:    ("https://open.spotify.com/track/456"),
		Date:       time.Date(2026, 2, 23, 0, 0, 0, 0, time.UTC),
	}

	result := newReleaseLine(release).HTML()

	require.Contains(t, result, "<b>TWICE</b>", "expected artist name, got %s", result)
	require.Contains(t, result, "With YOU-th", "expected album name, got %s", result)
	require.Contains(t, result, "ONE SPARK", "expected title track, got %s", result)
	require.Contains(t, result, `<a href="https://youtube.com/watch?v=123">YT</a>`, "expected YT link, got %s", result)
	require.Contains(t, result, `<a href="https://open.spotify.com/track/456">SP</a>`, "expected SP link, got %s", result)

	collabRelease := &model.Release{
		Artist: &model.Artist{
			Name: ("JEON SOMI"),
		},
		DisplayArtist: ("JVKE x JEON SOMI"),
		AlbumName:     ("Collab Single"),
		Date:          time.Date(2026, 2, 23, 0, 0, 0, 0, time.UTC),
	}
	collabResult := newReleaseLine(collabRelease).HTML()
	require.Contains(t, collabResult, "<b>JVKE x JEON SOMI</b>", "expected collab display artist name, got %s", collabResult)
}

func TestCleanReleaseString(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"“Title”", "Title"},
		{"\"Title\"", "Title"},
		{"1st Single – Song", "Song"},
		{"Pre-release “Drip”", "Pre-release “Drip”"},
		{"Pre-release – ‘Drip’", "Pre-release “Drip”"},
		{"", ""},
		{`"`, `"`},
		{"'", "'"},
		{`""`, ""},
		{`"'"`, "'"},
		{"“", "“"},
	}

	for _, tt := range tests {
		require.Equal(t, tt.expected, cleanReleaseString(tt.input), "cleanReleaseString(%q)", tt.input)
	}
}

func TestCleanReleaseTitle(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"{Title with braces}", "Title with braces"},
		{"   Spaced   Title   ", "Spaced Title"},
		{"Clean Title", "Clean Title"},
	}

	for _, tt := range tests {
		require.Equal(t, tt.want, CleanReleaseTitle(tt.input), "CleanReleaseTitle(%q)", tt.input)
	}
}

func TestCleanLink(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"https://youtube.com/watch?v=123", "https://youtube.com/watch?v=123"},
		{"https://youtube.com/@channelName", ""},
		{"https://youtube.com/channel/UC12345", ""},
		{"https://youtube.com/user/userName", ""},
		{"https://youtube.com/c/customName", ""},
		{"", ""},
	}

	for _, tt := range tests {
		require.Equal(t, tt.want, CleanLink(tt.input), "CleanLink(%q)", tt.input)
	}
}

func TestListHTMLEscapes(t *testing.T) {
	releases := ReleaseList{Title: "Artist releases for <x>"}
	require.Equal(t, "Artist releases for &lt;x&gt;:\n\nNo releases found", releases.HTML())

	artists := ArtistList{Female: []string{"A & B", "IVE"}}
	require.Equal(t, "<b>Female Artists:</b>\n<code>A &amp; B, IVE</code>\n\n<b>Male Artists:</b>\nempty\n\n"+
		"Total Artists: 2\nFemale: 2\nMale: 0", artists.HTML())
}

func TestLinkTo(t *testing.T) {
	for link, ok := range map[string]bool{
		"https://www.youtube.com/watch?v=1":   true,
		"https://youtu.be/1":                  true,
		"https://music.youtube.com/watch?v=1": true,
		"http://www.youtube.com/watch?v=1":    false,
		"https://youtube.com.evil.test/watch": false,
		"https://youtube.com@evil.test/watch": false,
		"https://user@youtube.com/watch?v=1":  false,
		"javascript:alert(1)//youtube.com":    false,
		"https://open.spotify.com/album/1":    false,
		"":                                    false,
	} {
		require.Equal(t, ok, linkTo(link, mvHosts) == link && link != "", link)
	}
	require.NotEmpty(t, linkTo("https://open.spotify.com/album/1", spotifyHosts))
}
