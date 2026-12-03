package scraper

import (
	"strings"
	"testing"
	"time"

	"log/slog"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/require"
)

func TestSplitTitle(t *testing.T) {
	tests := []struct {
		in, artist, album string
	}{
		{"Artist – Album Name", "Artist", "Album Name"},
		{"Artist - Album Name", "Artist", "Album Name"},
		{"Just Artist", "Just Artist", ""},
	}
	for _, tc := range tests {
		a, al := splitTitle(tc.in)
		require.Equal(t, tc.artist, a, "splitTitle(%q)", tc.in)
		require.Equal(t, tc.album, al, "splitTitle(%q)", tc.in)
	}
}

func TestFindDateInString(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"Release Date: March 15, 2024", "March 15, 2024"},
		{"march 5 2024", "March 5, 2024"},
		{"Offline\u00a0Date: December 31, 2023", "December 31, 2023"},
		{"no date here", ""},
	}
	for _, tc := range tests {
		require.Equal(t, tc.want, findDateInString(tc.in), "findDateInString(%q)", tc.in)
	}
}

func TestCleanArtistName(t *testing.T) {
	require.Equal(t, "BLACKPINK extra", cleanArtistName(" BLACKPINK \u202bextra\u202c "))
	require.Equal(t, "dodree (도드리)", cleanArtistName("dodree (도드리)"))
	require.Equal(t, "ICHILLIN' J", cleanArtistName("ICHILLIN’ J"))
	require.Equal(t, "can't be blue", cleanArtistName("can’t be blue"))
	require.Equal(t, "'hi'", cleanArtistName("‘hi’ 🔥★"))
}

func TestCleanAlbumURL(t *testing.T) {
	require.Equal(t, "https://kpopofficial.com/album/x/", cleanAlbumURL("https://kpopofficial.com/album/x/?utm=1#top"))
}

func TestUniqueStrings(t *testing.T) {
	in := []string{
		"https://kpopofficial.com/album/a/",
		"https://kpopofficial.com/album/a/?x=1",
		"https://kpopofficial.com/album/b/",
	}
	out := uniqueStrings(in)
	require.Len(t, out, 2, "uniqueStrings = %v", out)
	require.Equal(t, in[0], out[0], "uniqueStrings = %v", out)
	require.Equal(t, in[2], out[1], "uniqueStrings = %v", out)
}

func TestReleaseInMonthAndYear(t *testing.T) {
	d := time.Date(2024, time.March, 5, 0, 0, 0, 0, time.UTC)
	require.True(t, releaseInMonth(d, "march", "2024"), "expected date in march 2024")
	require.False(t, releaseInMonth(d, "april", "2024"), "date should not match other month/year")
	require.False(t, releaseInMonth(d, "march", "2023"), "date should not match other month/year")
	require.False(t, releaseInMonth(time.Time{}, "march", "2024"), "zero date must not match")
	require.True(t, releaseInYear(d, "2024"), "unexpected releaseInYear results")
	require.False(t, releaseInYear(d, "2025"), "unexpected releaseInYear results")
}

func TestParseEventPageFromDoc(t *testing.T) {
	html := `<html><body>
<h1 class="entry-title">NewJeans – How Sweet</h1>
<div class="entry-content">
<table>
<tr><td>Artist</td><td>NewJeans</td></tr>
<tr><td>Album</td><td>How Sweet</td></tr>
<tr><td>Title Track</td><td>How Sweet</td></tr>
<tr><td>Release Date</td><td>May 24, 2024</td></tr>
<tr><td>MV Release</td><td>May 24, 2024 <a href="https://shop.example.com">Buy</a></td></tr>
<tr><td>Tracklist</td><td><a href="/album/how-sweet">View</a></td></tr>
</table>
<iframe src="https://www.youtube.com/embed/fEw9f8u0BaM?si=abc"></iframe>
<a href="https://open.spotify.com/album/12345?si=x">Spotify</a>
</div></body></html>`

	f := &Fetcher{logger: slog.New(slog.DiscardHandler)}
	doc, err := newTestDoc(html)
	require.NoError(t, err, "failed to parse html")

	rels, links, err := f.parseEventPageFromDoc(doc, "https://kpopofficial.com/post/how-sweet")
	require.NoError(t, err)
	require.Len(t, rels, 2)

	first := rels[0]
	require.Equal(t, "NewJeans", first.Artist, "unexpected release metadata: %+v", first)
	require.Equal(t, "How Sweet", first.AlbumName, "unexpected release metadata: %+v", first)
	require.Equal(t, "How Sweet", first.TitleTrack, "unexpected release metadata: %+v", first)
	require.Equal(t, "How Sweet", first.Title, "main event title mismatch")
	require.Equal(t, time.Date(2024, time.May, 24, 0, 0, 0, 0, time.UTC), first.Date)
	require.Equal(t, "https://www.youtube.com/watch?v=fEw9f8u0BaM", first.MV)
	require.Equal(t, "https://open.spotify.com/album/12345", first.Spotify)

	require.Len(t, links, 2, "subLinks = %v", links)
	require.True(t, strings.HasSuffix(links[0], "/album/how-sweet"), "subLinks = %v", links)

	second := rels[1]
	require.Equal(t, "MV Release", second.Title, "secondary event title mismatch")
}

func TestParseEventPageFromDocFallbackDate(t *testing.T) {
	html := `<html><body>
<h1 class="entry-title">Artist – Album</h1>
<div class="entry-content"><p>Available since June 1, 2024 worldwide.</p></div>
</body></html>`

	f := &Fetcher{logger: slog.New(slog.DiscardHandler)}
	doc, err := newTestDoc(html)
	require.NoError(t, err, "failed to parse html")

	rels, _, err := f.parseEventPageFromDoc(doc, "https://kpopofficial.com/post/x")
	require.NoError(t, err)
	require.Len(t, rels, 1)
	require.Equal(t, time.Date(2024, time.June, 1, 0, 0, 0, 0, time.UTC), rels[0].Date)
}

func TestCleanCellText(t *testing.T) {
	require.Equal(t, "9th Mini Album – We made", cleanCellText("9th Mini Album – We made ()"))
	require.Equal(t, "Song (Inst.)", cleanCellText("Song ( ) (Inst.)"))
	require.Equal(t, "Artist", cleanCellText("  Artist\n"))
}

func TestSplitTitleSpacedDashOnly(t *testing.T) {
	a, al := splitTitle("IVE Pre-release – Looks Can Kill (2026)")
	require.Equal(t, "IVE Pre-release", a, "splitTitle should keep hyphenated words intact")
	require.Equal(t, "Looks Can Kill", al)
	a, al = splitTitle("KICK OFF THE WALL Pt. 1")
	require.Equal(t, "KICK OFF THE WALL Pt. 1", a)
	require.Empty(t, al)
}

func TestParseEventPageFromDocGreenShift(t *testing.T) {
	html := `<html><body>
<h1 class="entry-title">X:IN 1st Studio Album – Chain Reaction (2026)</h1>
<div class="entry-content">
<div class="gspb_container outer-a">
<div class="gspb_container inner-a"><div class="gspb_text">Artist</div></div>
<div class="gspb_container val-a"><span class="gspb_meta_value">X:IN</span></div>
</div>
<div class="gspb_container outer-b">
<div class="gspb_container inner-b"><div class="gspb_text">Release Date</div></div>
<div class="gspb_container val-b"><span class="gspb_meta_value">October 6, 2026 · Tuesday · 6 PM KST</span></div>
</div>
<div class="gspb_container outer-c">
<div class="gspb_container inner-c"><div class="gspb_text">Album</div></div>
<div class="gspb_container val-c"><span class="gspb_meta_value">1st Studio Album – Chain Reaction</span></div>
</div>
<div class="gspb_container outer-d">
<div class="gspb_container inner-d"><div class="gspb_text">Tracklist</div></div>
<div class="gspb_container val-d"><span class="gspb_meta_value">Title – “Chain Reaction”</span></div>
</div>
</div></body></html>`

	f := &Fetcher{logger: slog.New(slog.DiscardHandler)}
	doc, err := newTestDoc(html)
	require.NoError(t, err, "failed to parse html")

	rels, _, err := f.parseEventPageFromDoc(doc, "https://kpopofficial.com/album/xin-chain-reaction")
	require.NoError(t, err)
	require.Len(t, rels, 1, "rels = %+v", rels)
	require.Equal(t, "X:IN", rels[0].Artist)
	require.Equal(t, "1st Studio Album – Chain Reaction", rels[0].AlbumName)
	require.Equal(t, "1st Studio Album – Chain Reaction", rels[0].Title)
	require.Equal(t, time.Date(2026, time.October, 6, 0, 0, 0, 0, time.UTC), rels[0].Date)
	require.Equal(t, "Chain Reaction", rels[0].TitleTrack)
}

func TestParseEventPageFromDocGreenShiftPreRelease(t *testing.T) {
	html := `<html><body>
<h1 class="entry-title">ATEEZ Pre-release – Drip (2026)</h1>
<div class="entry-content">
<div class="gspb_container outer-a">
<div class="gspb_container inner-a"><div class="gspb_text">Release Date</div></div>
<div class="gspb_container val-a"><span class="gspb_meta_value">October 23, 2026 · Friday · 1 PM KST</span></div>
</div>
<div class="gspb_container outer-b">
<div class="gspb_container inner-b"><div class="gspb_text">Album</div></div>
<div class="gspb_container val-b"><span class="gspb_meta_value">15th Mini Album – GOLDEN HOUR : Part.6</span></div>
</div>
<div class="gspb_container outer-c">
<div class="gspb_container inner-c"><div class="gspb_text">Tracklist</div></div>
<div class="gspb_container val-c"><span class="gspb_meta_value">Pre-release – “Drip”</span></div>
</div>
<iframe src="https://www.youtube.com/embed/videoseries?si=abc&list=OLAK5uy_x"></iframe>
</div></body></html>`

	f := &Fetcher{logger: slog.New(slog.DiscardHandler)}
	doc, err := newTestDoc(html)
	require.NoError(t, err, "failed to parse html")

	rels, _, err := f.parseEventPageFromDoc(doc, "https://kpopofficial.com/album/ateez-drip")
	require.NoError(t, err)
	require.Len(t, rels, 1, "rels = %+v", rels)
	require.Equal(t, "Pre-release “Drip”", rels[0].Title)
	require.Equal(t, "15th Mini Album – GOLDEN HOUR : Part.6", rels[0].AlbumName)
	require.Empty(t, rels[0].TitleTrack)
	require.Equal(t, "https://www.youtube.com/playlist?list=OLAK5uy_x", rels[0].MV)
}

func TestParseEventPageFromDocGreenShiftMultiDate(t *testing.T) {
	f := &Fetcher{logger: slog.New(slog.DiscardHandler)}

	t.Run("date then label with main date deduplicated", func(t *testing.T) {
		html := `<html><body>
<h1 class="entry-title">ONEW 1st Single Album – Illusion (2026)</h1>
<div class="entry-content">
<div class="gspb_container outer-a">
  <div class="gspb_container inner-a"><div class="gspb_text">Release Date</div></div>
  <div class="gspb_container val-a">
    <div class="gspb_meta"><span class="gspb_meta_value">October 20, 2026 · Tuesday · KST</span></div>
    <div class="gspb_text">September 29, 2026 · Tuesday: <br>&#8220;Mind Games&#8221; Release<br>October 7, 2026 · Wednesday · KST:<br>&#8220;Tic Tac Toe&#8221; Release<br>October 20, 2026 · Tuesday · KST:<br>3rd Title Track Release / Album Release</div>
  </div>
</div>
<div class="gspb_container outer-b">
  <div class="gspb_container inner-b"><div class="gspb_text">Album</div></div>
  <div class="gspb_container val-b"><span class="gspb_meta_value">1st Single Album – Illusion</span></div>
</div>
<div class="gspb_container outer-c">
  <div class="gspb_container inner-c"><div class="gspb_text">Tracklist</div></div>
  <div class="gspb_container val-c"><span class="gspb_meta_value">Title – &#8220;Illusion&#8221;</span></div>
</div>
</div></body></html>`
		doc, err := newTestDoc(html)
		require.NoError(t, err)
		rels, _, err := f.parseEventPageFromDoc(doc, "https://kpopofficial.com/album/onew-chakgak")
		require.NoError(t, err)
		require.Len(t, rels, 3, "rels = %+v", rels)
		require.Equal(t, "1st Single Album – Illusion", rels[0].Title)
		require.Equal(t, time.Date(2026, time.October, 20, 0, 0, 0, 0, time.UTC), rels[0].Date)
		require.Equal(t, "“Mind Games” Release", rels[1].Title)
		require.Equal(t, time.Date(2026, time.September, 29, 0, 0, 0, 0, time.UTC), rels[1].Date)
		require.Equal(t, "“Tic Tac Toe” Release", rels[2].Title)
		require.Equal(t, time.Date(2026, time.October, 7, 0, 0, 0, 0, time.UTC), rels[2].Date)
	})

	t.Run("label then date", func(t *testing.T) {
		html := `<html><body>
<h1 class="entry-title">A2O SOUL Debut Pre-Release Single – SUPERSTAR (2026)</h1>
<div class="entry-content">
<div class="gspb_container outer-a">
  <div class="gspb_container inner-a"><div class="gspb_text">Release Date</div></div>
  <div class="gspb_container val-a">
    <div class="gspb_meta"><span class="gspb_meta_value">October 13, 2026 · Tuesday · 6 PM KST</span></div>
    <div class="gspb_text">MV RELEASE<br>October 12, 2026 · Monday · 6 PM KST<br>SINGLE RELEASE<br>October 13, 2026 · Tuesday · 6 PM KST</div>
  </div>
</div>
<div class="gspb_container outer-b">
  <div class="gspb_container inner-b"><div class="gspb_text">Album</div></div>
  <div class="gspb_container val-b"><span class="gspb_meta_value">Debut Album Pre-Release Single – SUPERSTAR</span></div>
</div>
</div></body></html>`
		doc, err := newTestDoc(html)
		require.NoError(t, err)
		rels, _, err := f.parseEventPageFromDoc(doc, "https://kpopofficial.com/album/a2o-soul-superstar")
		require.NoError(t, err)
		require.Len(t, rels, 2, "rels = %+v", rels)
		require.Equal(t, "Debut Album Pre-Release Single – SUPERSTAR", rels[0].Title)
		require.Equal(t, time.Date(2026, time.October, 13, 0, 0, 0, 0, time.UTC), rels[0].Date)
		require.Equal(t, "MV RELEASE", rels[1].Title)
		require.Equal(t, time.Date(2026, time.October, 12, 0, 0, 0, 0, time.UTC), rels[1].Date)
	})

	t.Run("album release line in Album container", func(t *testing.T) {
		html := `<html><body>
<h1 class="entry-title">IVE Pre-release – Looks Can Kill (2026)</h1>
<div class="entry-content">
<div class="gspb_container outer-a">
  <div class="gspb_container inner-a"><div class="gspb_text">Release Date</div></div>
  <div class="gspb_container val-a"><span class="gspb_meta_value">October 19, 2026 · Monday · KST</span></div>
</div>
<div class="gspb_container outer-b">
  <div class="gspb_container inner-b"><div class="gspb_text">Album</div></div>
  <div class="gspb_container val-b">
    <div class="gspb_meta"><span class="gspb_meta_value">EP – Looks Can Kill</span></div>
    <div class="gspb_text">Album Release – October 26, 2026</div>
  </div>
</div>
<div class="gspb_container outer-c">
  <div class="gspb_container inner-c"><div class="gspb_text">Tracklist</div></div>
  <div class="gspb_container val-c"><span class="gspb_meta_value">Pre-release – &#8220;Looks Can Kill&#8221;</span></div>
</div>
</div></body></html>`
		doc, err := newTestDoc(html)
		require.NoError(t, err)
		rels, _, err := f.parseEventPageFromDoc(doc, "https://kpopofficial.com/album/ive-pre-release-looks-can-kill")
		require.NoError(t, err)
		require.Len(t, rels, 2, "rels = %+v", rels)
		require.Equal(t, "Pre-release “Looks Can Kill”", rels[0].Title)
		require.Equal(t, time.Date(2026, time.October, 19, 0, 0, 0, 0, time.UTC), rels[0].Date)
		require.Equal(t, "EP – Looks Can Kill", rels[1].Title)
		require.Equal(t, time.Date(2026, time.October, 26, 0, 0, 0, 0, time.UTC), rels[1].Date)
	})

	t.Run("same line colon separator", func(t *testing.T) {
		html := `<html><body>
<h1 class="entry-title">YESUNG 2nd Album – Where We Are (2026)</h1>
<div class="entry-content">
<div class="gspb_container outer-a">
  <div class="gspb_container inner-a"><div class="gspb_text">Release Date</div></div>
  <div class="gspb_container val-a">
    <div class="gspb_meta"><span class="gspb_meta_value">October 6, 2026 · Tuesday · 6 PM KST</span></div>
    <div class="gspb_text">September 28, 2026: Pre-release &#8220;Winds of Time&#8221;<br>October 6, 2026 · Tuesday · 6 PM KST: Album Release</div>
  </div>
</div>
<div class="gspb_container outer-b">
  <div class="gspb_container inner-b"><div class="gspb_text">Album</div></div>
  <div class="gspb_container val-b"><span class="gspb_meta_value">2nd Album – Where We Are</span></div>
</div>
</div></body></html>`
		doc, err := newTestDoc(html)
		require.NoError(t, err)
		rels, _, err := f.parseEventPageFromDoc(doc, "https://kpopofficial.com/album/yesung-where-we-are")
		require.NoError(t, err)
		require.Len(t, rels, 2, "rels = %+v", rels)
		require.Equal(t, "2nd Album – Where We Are", rels[0].Title)
		require.Equal(t, time.Date(2026, time.October, 6, 0, 0, 0, 0, time.UTC), rels[0].Date)
		require.Equal(t, "Pre-release “Winds of Time”", rels[1].Title)
		require.Equal(t, time.Date(2026, time.September, 28, 0, 0, 0, 0, time.UTC), rels[1].Date)
	})
}

func TestParseEventPageFromDocPreReleaseTitleAndSpotifyFilter(t *testing.T) {
	f := &Fetcher{logger: slog.New(slog.DiscardHandler)}
	html := `<html><body>
<h1 class="entry-title">A2O SOUL – SUPERSTAR (2026)</h1>
<div class="entry-content">
<div class="gspb_container outer-a">
  <div class="gspb_container inner-a"><div class="gspb_text">Release Date</div></div>
  <div class="gspb_container val-a"><span class="gspb_meta_value">October 13, 2026</span></div>
</div>
<div class="gspb_container outer-b">
  <div class="gspb_container inner-b"><div class="gspb_text">Tracklist</div></div>
  <div class="gspb_container val-b"><span class="gspb_meta_value">Pre-release Title – &#8220;SUPERSTAR&#8221;</span></div>
</div>
<iframe src="https://open.spotify.com/embed/artist/4F9V7425qp8GwTYw3Nq1xS?utm_source=generator"></iframe>
<a href="https://open.spotify.com/artist/4F9V7425qp8GwTYw3Nq1xS?si=abc">Spotify</a>
</div></body></html>`
	doc, err := newTestDoc(html)
	require.NoError(t, err)
	rels, _, err := f.parseEventPageFromDoc(doc, "https://kpopofficial.com/album/a2o")
	require.NoError(t, err)
	require.Len(t, rels, 1)
	require.Equal(t, "Pre-release “SUPERSTAR”", rels[0].Title)
	require.Equal(t, "SUPERSTAR", rels[0].TitleTrack)
	require.Empty(t, rels[0].Spotify, "Spotify artist link must be ignored")

	htmlWithAlbum := strings.Replace(html,
		`<a href="https://open.spotify.com/artist/4F9V7425qp8GwTYw3Nq1xS?si=abc">Spotify</a>`,
		`<a href="https://open.spotify.com/artist/4F9V7425qp8GwTYw3Nq1xS?si=abc">Artist</a><a href="https://open.spotify.com/album/1DzXeVnrXrHT6hciDfbGLf?si=xyz">Album</a>`,
		1)
	doc2, err := newTestDoc(htmlWithAlbum)
	require.NoError(t, err)
	rels2, _, err := f.parseEventPageFromDoc(doc2, "https://kpopofficial.com/album/a2o")
	require.NoError(t, err)
	require.Len(t, rels2, 1)
	require.Equal(t, "https://open.spotify.com/album/1DzXeVnrXrHT6hciDfbGLf", rels2[0].Spotify)
}

func TestTrackName(t *testing.T) {
	require.Equal(t, "Human Extinction / NA NA NA", trackName("“Human Extinction”, “NA NA NA”"))
	require.Equal(t, "PASS / Thereafter", trackName("“PASS”“Thereafter”"))
	require.Equal(t, "MUAH!", trackName("MUAH!"))
}

func TestParseEventPageFromDocTBATrack(t *testing.T) {
	html := `<html><body>
<h1 class="entry-title">RIIZE – Digital Single</h1>
<div class="entry-content">
<table>
<tr><td>Artist</td><td>RIIZE</td></tr>
<tr><td>Album</td><td>Digital Single</td></tr>
<tr><td>Title Track</td><td>To Be Announced (TBA)</td></tr>
<tr><td>Release Date</td><td>October 26, 2026</td></tr>
</table>
</div></body></html>`

	f := &Fetcher{logger: slog.New(slog.DiscardHandler)}
	doc, err := newTestDoc(html)
	require.NoError(t, err, "failed to parse html")

	rels, _, err := f.parseEventPageFromDoc(doc, "https://kpopofficial.com/album/riize")
	require.NoError(t, err)
	require.Len(t, rels, 1)
	require.Empty(t, rels[0].TitleTrack, "TBA title track must not be stored")
}

func newTestDoc(html string) (*goquery.Document, error) {
	return goquery.NewDocumentFromReader(strings.NewReader(html))
}

func TestMonthAndYearWindow(t *testing.T) {
	after, before, err := monthWindow("May", "2024")
	require.NoError(t, err, "unexpected error for valid month")
	require.False(t, after.After(before), "after %v should be before %v", after, before)

	_, _, err = monthWindow("InvalidMonth", "2024")
	require.Error(t, err, "expected error for invalid month")
	_, _, err = monthWindow("May", "-1")
	require.Error(t, err, "expected error for invalid year")

	yAfter, yBefore, err := yearWindow("2024")
	require.NoError(t, err, "unexpected error for valid year")
	require.False(t, yAfter.After(yBefore), "year after %v should be before %v", yAfter, yBefore)
	_, _, err = yearWindow("invalid")
	require.Error(t, err, "expected error for invalid year")
}
