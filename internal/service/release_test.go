package service

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
	"testing"
	"time"

	"log/slog"

	"github.com/stretchr/testify/require"

	"gemfactory/internal/model"
	"gemfactory/internal/scraper"
)

func TestValidateRelease(t *testing.T) {
	valid := &model.Release{ArtistID: 1, Title: ("X"), Date: time.Now()}
	require.NoError(t, NewReleaseService(nil, nil, nil, nil).validateRelease(valid), "expected valid release")

	cases := []*model.Release{
		nil,
		{Title: ("X"), Date: time.Now()},
		{ArtistID: 1, Date: time.Now()},
		{ArtistID: 1, Title: ("  ")},
	}
	svc := &ReleaseService{}
	for i, c := range cases {
		require.Error(t, svc.validateRelease(c), "case %d: expected validation error", i)
	}
}

func TestCleanReleaseTitleAndLink(t *testing.T) {
	require.Equal(t, "Multi word title", CleanReleaseTitle("  {Multi  word \n title }"))

	for _, link := range []string{
		"https://youtube.com/@channel",
		"https://www.youtube.com/channel/abc",
		"https://youtube.com/user/name",
		"https://youtube.com/c/name",
	} {
		require.Empty(t, CleanLink(link), "CleanLink(%q) should be empty", link)
	}
	require.Equal(t, "https://youtu.be/abc123", CleanLink("https://youtu.be/abc123"), "CleanLink dropped valid link")
	require.Empty(t, CleanLink(""), `CleanLink("") should stay empty`)
}

func TestFindArtist(t *testing.T) {
	aespa := &model.Artist{ArtistID: 1, Name: ("aespa")}
	blackpink := &model.Artist{ArtistID: 2, Name: ("BLACKPINK")}
	txt := &model.Artist{ArtistID: 3, Name: ("TXT")}
	classy := &model.Artist{ArtistID: 4, Name: ("CLASS:y")}
	lightsum := &model.Artist{ArtistID: 5, Name: ("LIGHTSUM")}
	somi := &model.Artist{ArtistID: 6, Name: ("JEON SOMI")}
	solar := &model.Artist{ArtistID: 7, Name: ("Solar")}
	zico := &model.Artist{ArtistID: 8, Name: ("ZICO")}
	apink := &model.Artist{ArtistID: 9, Name: ("Apink")}
	gfriend := &model.Artist{ArtistID: 10, Name: ("GFRIEND")}
	omg := &model.Artist{ArtistID: 11, Name: ("OH MY GIRL")}
	irene := &model.Artist{ArtistID: 12, Name: ("IRENE")}
	redvelvet := &model.Artist{ArtistID: 13, Name: ("Red Velvet")}
	kave := &model.Artist{ArtistID: 14, Name: ("KAVE")}
	wooah := &model.Artist{ArtistID: 15, Name: ("WOOAH")}
	ichillin := &model.Artist{ArtistID: 16, Name: ("ICHILLIN'")}

	var artists []model.Artist
	for _, a := range []*model.Artist{
		aespa, blackpink, txt, classy, lightsum, somi, solar, zico, apink, gfriend, omg, irene, redvelvet, kave, wooah, ichillin,
	} {
		artists = append(artists, *a)
	}
	idx := newArtistIndex(artists)

	tests := []struct {
		in   string
		want *model.Artist
	}{
		{"Aespa", aespa},
		{"  AESPA  ", aespa},
		{"aespa (Karina)", aespa},
		{"aespa (JP)", aespa},
		{"aespa - Drama", aespa},
		{"BLACKPINK & Rosé", blackpink},
		{"TOMORROW X TOGETHER", txt},
		{"TOMORROW X TOGETHER (JP)", txt},
		{"CLASSy", classy},
		{"LIGHTSUM(SANGAH, CHOWON, JUHYEON)", lightsum},
		{"JVKE x JEON SOMI", somi},
		{"Solar x Accusefive", solar},
		{"ZICO, Crush", zico},
		{"JEONG EUNJI (Apink)", apink},
		{"YERIN (GFRIEND)", gfriend},
		{"Hyojung/MIMI (OH MY GIRL)", omg},
		{"IRENE (Red Velvet)", irene},
		{"ICHILLIN J", ichillin},
		{"ICHILLIN' J", ichillin},
		{"Unknown Artist", nil},
		{"PLAVE", nil},
		{"WOODZ", nil},
		{"SORAN", nil},
	}
	for _, tc := range tests {
		got := idx.find(tc.in)
		require.Equal(t, tc.want, got, "findArtist(%q)", tc.in)
	}
}

func TestGetReleasesForMonthDedupAndGenderFilter(t *testing.T) {
	day := time.Date(2024, time.May, 24, 0, 0, 0, 0, time.UTC)
	girl := &model.Artist{ArtistID: 1, Name: ("aespa"), Gender: model.GenderFemale}
	boy := &model.Artist{ArtistID: 2, Name: ("Stray Kids"), Gender: model.GenderMale}

	releases := []model.Release{
		{Artist: girl, ArtistID: 1, Title: ("How Sweet"), AlbumName: ("How Sweet"), Date: day},
		// duplicate of the first one, only adds MV and Spotify links
		{Artist: girl, ArtistID: 1, Title: ("How Sweet"), AlbumName: ("How Sweet"), Date: day,
			MV: ("https://youtu.be/x1"), Spotify: ("https://open.spotify.com/x1")},
		{Artist: boy, ArtistID: 2, Title: ("Lose My Breath"), AlbumName: ("Lose My Breath"), Date: day},
	}

	repo := &mockReleaseRepo{byDateRange: releases}
	svc := &ReleaseService{repo: repo, logger: slog.New(slog.DiscardHandler)}

	allList, err := svc.GetReleasesForMonth(context.Background(), "may-2024", false, false)
	require.NoError(t, err)
	all := allList.HTML()
	require.Equal(t, 1, strings.Count(all, "<b>aespa</b>"), "expected dedup to keep single aespa line:\n%s", all)
	require.Contains(t, all, "https://youtu.be/x1", "dedup must merge MV and Spotify links from duplicates")
	require.Contains(t, all, "https://open.spotify.com/x1", "dedup must merge MV and Spotify links from duplicates")
	require.Contains(t, all, "Releases for May 2024", "unexpected output header/content:\n%s", all)
	require.Contains(t, all, "<b>Stray Kids</b>", "unexpected output header/content:\n%s", all)

	femaleList, err := svc.GetReleasesForMonth(context.Background(), "may-2024", true, false)
	require.NoError(t, err)
	female := femaleList.HTML()
	require.NotContains(t, female, "Stray Kids", "female filter failed:\n%s", female)
	require.Contains(t, female, "aespa", "female filter failed:\n%s", female)

	maleList, err := svc.GetReleasesForMonth(context.Background(), "may-2024", false, true)
	require.NoError(t, err)
	male := maleList.HTML()
	require.NotContains(t, male, "aespa", "male filter failed:\n%s", male)
	require.Contains(t, male, "Stray Kids", "male filter failed:\n%s", male)

	repoEmpty := &mockReleaseRepo{}
	emptySvc := &ReleaseService{repo: repoEmpty, logger: slog.New(slog.DiscardHandler)}
	outList, err := emptySvc.GetReleasesForMonth(context.Background(), "may-2024", false, false)
	require.NoError(t, err)
	out := outList.HTML()
	require.Contains(t, out, "No releases found", "expected empty message, got:\n%s", out)
}

func TestUpsertMatching(t *testing.T) {
	day := time.Date(2024, time.May, 24, 0, 0, 0, 0, time.UTC)
	save := func(svc *ReleaseService, repo *mockReleaseRepo, r *model.Release) error {
		_, _, err := svc.upsert(context.Background(), r, repo.byArtist)
		return err
	}
	newSvc := func(existing ...model.Release) (*ReleaseService, *mockReleaseRepo) {
		repo := &mockReleaseRepo{byArtist: existing}
		return &ReleaseService{repo: repo, logger: slog.New(slog.DiscardHandler)}, repo
	}
	base := model.Release{ReleaseID: 1, ArtistID: 1, Title: "Old", AlbumName: "Album One", Date: day, SourceURL: "https://x/1"}

	t.Run("source match updates", func(t *testing.T) {
		svc, repo := newSvc(base)
		require.NoError(t, save(svc, repo, &model.Release{ArtistID: 1, Title: "New", AlbumName: "Other", Date: day, SourceURL: "https://x/1"}))
		require.Empty(t, repo.created)
		require.Len(t, repo.updated, 1)
		require.Equal(t, "New", repo.updated[0].Title)
	})
	t.Run("track match updates", func(t *testing.T) {
		b := base
		b.SourceURL, b.TitleTrack = "", "Hit"
		svc, repo := newSvc(b)
		require.NoError(t, save(svc, repo, &model.Release{ArtistID: 1, Title: "T", AlbumName: "Zzz", TitleTrack: "Hit", Date: day}))
		require.Empty(t, repo.created)
		require.Len(t, repo.updated, 1)
	})
	t.Run("placeholder skipped", func(t *testing.T) {
		svc, repo := newSvc(base)
		require.NoError(t, save(svc, repo, &model.Release{ArtistID: 1, Title: "Pre", AlbumName: "Album", Date: day}))
		require.Empty(t, repo.created)
		require.Empty(t, repo.updated)
	})
	t.Run("different date creates", func(t *testing.T) {
		svc, repo := newSvc(base)
		require.NoError(t, save(svc, repo, &model.Release{ArtistID: 1, Title: "Next", AlbumName: "Album Two", Date: day.AddDate(0, 0, 7)}))
		require.Len(t, repo.created, 1)
		require.Empty(t, repo.updated)
	})
	t.Run("same-date duplicate dropped", func(t *testing.T) {
		dup := model.Release{ReleaseID: 2, ArtistID: 1, Title: "Album One", AlbumName: "", MV: "https://youtu.be/a", Date: day}
		svc, repo := newSvc(base, dup)
		require.NoError(t, save(svc, repo, &model.Release{ArtistID: 1, Title: "New", AlbumName: "Album One", Date: day, SourceURL: "https://x/1"}))
		require.Equal(t, []int{2}, repo.deleted)
		require.Equal(t, "https://youtu.be/a", repo.updated[0].MV)
	})
}

func TestRescrapeKeepsOtherReleasesOfTheDay(t *testing.T) {
	day := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	for name, rows := range map[string][]model.Release{
		"same title track": {
			{ReleaseID: 1, ArtistID: 1, Title: "Alpha", AlbumName: "Alpha", TitleTrack: "Song", Date: day, SourceURL: "https://x/1"},
			{ReleaseID: 2, ArtistID: 1, Title: "Beta", AlbumName: "Beta", TitleTrack: "Song", Date: day, SourceURL: "https://x/2"},
		},
		"one without an album": {
			{ReleaseID: 1, ArtistID: 1, Title: "Alpha", Date: day, SourceURL: "https://x/1"},
			{ReleaseID: 2, ArtistID: 1, Title: "Beta", AlbumName: "Beta", Date: day, SourceURL: "https://x/2"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo := &mockReleaseRepo{}
			svc := &ReleaseService{repo: repo, logger: slog.New(slog.DiscardHandler)}
			stored := slices.Clone(rows)
			for _, scraped := range rows {
				scraped.ReleaseID = 0
				var err error
				stored, _, err = svc.upsert(context.Background(), &scraped, stored)
				require.NoError(t, err)
			}
			require.Empty(t, repo.created)
			require.Empty(t, repo.deleted)
			require.Len(t, stored, 2)
			lines := releaseLines(stored)
			require.Len(t, lines, 2)
			require.Contains(t, lines[0].Detail, "Alpha")
			require.Contains(t, lines[1].Detail, "Beta")
		})
	}
}

func TestNewPostUpdatesItsOwnAlbum(t *testing.T) {
	day := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	repo := &mockReleaseRepo{}
	svc := &ReleaseService{repo: repo, logger: slog.New(slog.DiscardHandler)}
	stored := []model.Release{
		{ReleaseID: 1, ArtistID: 1, Title: "Beta", AlbumName: "Beta", TitleTrack: "Song", Date: day, SourceURL: "https://x/1"},
		{ReleaseID: 2, ArtistID: 1, Title: "Alpha", AlbumName: "Alpha", Date: day, SourceURL: "https://x/2"},
	}
	scraped := model.Release{ArtistID: 1, Title: "Alpha", AlbumName: "Alpha", TitleTrack: "SONG", Date: day, SourceURL: "https://x/3"}
	stored, _, err := svc.upsert(context.Background(), &scraped, stored)
	require.NoError(t, err)
	require.Empty(t, repo.deleted)
	require.Equal(t, 2, repo.updated[0].ReleaseID)
	require.Len(t, stored, 2)

	gamma := model.Release{ArtistID: 1, Title: "Gamma", AlbumName: "Gamma", TitleTrack: "Song", Date: day, SourceURL: "https://x/4"}
	_, _, err = svc.upsert(context.Background(), &gamma, stored)
	require.NoError(t, err)
	require.Len(t, repo.created, 1, "one song on two albums is two releases")
}

func TestFailedSaveKeepsDuplicates(t *testing.T) {
	day := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	repo := &mockReleaseRepo{errUpdate: errors.New("timeout")}
	svc := &ReleaseService{repo: repo, logger: slog.New(slog.DiscardHandler)}
	stored := []model.Release{
		{ReleaseID: 1, ArtistID: 1, Title: "A", AlbumName: "A", Date: day},
		{ReleaseID: 2, ArtistID: 1, Title: "A", AlbumName: "A", MV: "https://youtu.be/a", Date: day},
	}
	_, _, err := svc.upsert(context.Background(), &model.Release{ArtistID: 1, Title: "A", AlbumName: "A", Date: day}, stored)
	require.Error(t, err)
	require.Empty(t, repo.deleted)
}

func TestPlaceholderTitleKeepsTheStoredOne(t *testing.T) {
	day := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	repo := &mockReleaseRepo{}
	svc := &ReleaseService{repo: repo, logger: slog.New(slog.DiscardHandler)}
	scraped := model.Release{ArtistID: 1, Title: "N/A", AlbumName: "Album", Date: day, SourceURL: "https://x/1"}

	fresh := scraped
	_, _, err := svc.upsert(context.Background(), &fresh, nil)
	require.NoError(t, err)
	require.Equal(t, "Album", repo.created[0].Title, "a new row needs some title")

	stored := []model.Release{{ReleaseID: 1, ArtistID: 1, Title: "Good", AlbumName: "Album", Date: day, SourceURL: "https://x/1"}}
	stored, _, err = svc.upsert(context.Background(), &scraped, stored)
	require.NoError(t, err)
	require.Equal(t, "Good", stored[0].Title)
}

func TestDropPlaceholdersTitleTrack(t *testing.T) {
	for track, want := range map[string]string{
		"TBA": "", "To Be Announced (TBA)": "", "N/A": "", "Alpha / TBA": "Alpha / TBA",
		"To Be Announced (title track)": "", "사랑 / TBA": "사랑 / TBA", "Football": "Football",
	} {
		r := model.Release{TitleTrack: track}
		dropPlaceholders(&r)
		require.Equal(t, want, r.TitleTrack, track)
	}
}

func TestNearestYear(t *testing.T) {
	december := time.Date(2026, time.December, 22, 0, 0, 0, 0, time.UTC)
	january := time.Date(2027, time.January, 3, 0, 0, 0, 0, time.UTC)
	require.Equal(t, 2027, nearestYear(1, december))
	require.Equal(t, 2026, nearestYear(12, december))
	require.Equal(t, 2026, nearestYear(12, january))
	require.Equal(t, 2027, nearestYear(1, january))
}

func TestGetReleasesForMonthKeepsExplicitYear(t *testing.T) {
	repo := &mockReleaseRepo{}
	svc := &ReleaseService{repo: repo, logger: slog.New(slog.DiscardHandler)}
	_, err := svc.GetReleasesForMonth(context.Background(), "january-2020", false, false)
	require.NoError(t, err)
	require.Equal(t, 2020, repo.rangeStart.Year())
}

func TestFindExistingIgnoresEmptyTracks(t *testing.T) {
	day := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	existing := []model.Release{{ReleaseID: 1, Title: "Album X", AlbumName: "Album X", Date: day, SourceURL: "https://x/1"}}
	other := &model.Release{Title: "Other Y", AlbumName: "Other Y", Date: day, SourceURL: "https://x/2"}
	require.Nil(t, findExisting(existing, other))
	existing[0].SourceURL, other.SourceURL = "", ""
	require.Nil(t, findExisting(existing, other), "two missing tracks are not the same song")
}

func TestParseReleasesRejectsParallelRun(t *testing.T) {
	s := NewReleaseService(&mockReleaseRepo{}, nil, nil, slog.New(slog.DiscardHandler))
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.ParseReleasesForMonth(context.Background(), "march-2026")
	require.ErrorIs(t, err, ErrParseRunning)
	_, err = s.ParseReleasesForYear(context.Background(), "2026")
	require.ErrorIs(t, err, ErrParseRunning)
	require.Nil(t, s.LastParse(), "a skipped run is not recorded")
}

func TestResolveMonth(t *testing.T) {
	now := time.Date(2026, time.December, 24, 0, 0, 0, 0, time.UTC)
	for query, want := range map[string]int{"March": 2026, "november": 2026, "january": 2027, "march-2025": 2025, "march-x": 2026} {
		_, year := resolveMonth(query, now)
		require.Equal(t, want, year, query)
	}
}

func TestReleaseLinesMergeOneAlbum(t *testing.T) {
	day := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	rows := []model.Release{
		{ReleaseID: 1, ArtistID: 1, Title: "X", AlbumName: "N/A", MV: "N/A", Date: day},
		{ReleaseID: 2, ArtistID: 1, Title: "Album Release", AlbumName: "1st Single Album – X", TitleTrack: "Football", MV: "https://youtu.be/a", Date: day},
		{ReleaseID: 3, ArtistID: 1, Title: "Other", AlbumName: "Other", TitleTrack: "To Be Announced (TBA)", Date: day},
		{ReleaseID: 4, ArtistID: 2, Title: "X", AlbumName: "X", Date: day},
		{ReleaseID: 5, ArtistID: 1, Title: "X", AlbumName: "X", Date: day.AddDate(0, 0, 1)},
	}
	lines := releaseLines(rows)
	require.Len(t, lines, 4)
	require.Equal(t, "X | Football", lines[0].Detail)
	require.Equal(t, "https://youtu.be/a", lines[0].MV)
	require.Equal(t, "Other", lines[1].Detail)
}

func TestArtistIndexCollisions(t *testing.T) {
	long := model.Artist{ArtistID: 1, Name: "TOMORROW X TOGETHER"}
	txt := model.Artist{ArtistID: 2, Name: "TXT"}
	find := func(name string, artists ...model.Artist) int {
		if a := newArtistIndex(artists).find(name); a != nil {
			return a.ArtistID
		}
		return 0
	}
	for _, name := range []string{"TXT", "Tomorrow X Together"} {
		require.Equal(t, 1, find(name, long), name)
		require.Equal(t, 2, find(name, txt), name)
		require.Equal(t, 2, find(name, long, txt), name)
		require.Equal(t, 2, find(name, txt, long), name)
	}

	a, b := model.Artist{ArtistID: 5, Name: "CLASS:y"}, model.Artist{ArtistID: 4, Name: "CLASSY"}
	require.Equal(t, 5, find("class:Y", a, b), "an exact name beats a normalized one")
	require.Equal(t, 4, find("CLASS-Y", a, b), "the lowest ID wins a tie")
	require.Zero(t, find("Ü", model.Artist{ArtistID: 1, Name: "Ö"}), "names without comparable letters never match")
}

func newUpsertService(repo *mockReleaseRepo) *ReleaseService {
	return &ReleaseService{repo: repo, logger: slog.New(slog.DiscardHandler)}
}

func TestUpsertKeepsDistinctAlbums(t *testing.T) {
	day := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		stored, scraped model.Release
		created         int
	}{
		"prefix without a separator": {
			model.Release{ReleaseID: 1, Title: "Alpha", AlbumName: "Alpha"}, model.Release{Title: "A", AlbumName: "A"}, 1},
		"prefix with a separator": {
			model.Release{ReleaseID: 1, Title: "Alpha Deluxe", AlbumName: "Alpha Deluxe"}, model.Release{Title: "Pre", AlbumName: "Alpha"}, 0},
		"no album and no source": {
			model.Release{ReleaseID: 1, Title: "Alpha"}, model.Release{Title: "Beta", AlbumName: "Beta"}, 1},
	} {
		repo := &mockReleaseRepo{}
		tc.stored.ArtistID, tc.stored.Date, tc.scraped.ArtistID, tc.scraped.Date = 1, day, 1, day
		_, saved, err := newUpsertService(repo).upsert(t.Context(), &tc.scraped, []model.Release{tc.stored})
		require.NoError(t, err)
		require.Len(t, repo.created, tc.created, name)
		require.Equal(t, tc.created > 0, saved, name)
		require.Empty(t, repo.updated, name)
	}
}

func TestUpsertSamePostShorterAlbumUpdates(t *testing.T) {
	day := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	repo := &mockReleaseRepo{}
	stored := []model.Release{{ReleaseID: 1, ArtistID: 1, Title: "Alpha (TBA)", AlbumName: "Alpha (TBA)", Date: day, SourceURL: "https://x/1"}}
	_, _, err := newUpsertService(repo).upsert(t.Context(), &model.Release{ArtistID: 1, Title: "Alpha", AlbumName: "Alpha", Date: day, SourceURL: "https://x/1"}, stored)
	require.NoError(t, err)
	require.Equal(t, "Alpha", repo.updated[0].AlbumName, "the post renamed its album")
}

func TestUpsertLeavesInputAloneAndSkipsNoops(t *testing.T) {
	day := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	stored := []model.Release{{ReleaseID: 1, ArtistID: 1, DisplayArtist: "aespa", Title: "A", AlbumName: "A", Date: day, SourceURL: "https://x/1"}}
	before := slices.Clone(stored)
	scraped := func(display string) *model.Release {
		return &model.Release{ArtistID: 1, DisplayArtist: display, Title: "A", AlbumName: "A", Date: day, SourceURL: "https://x/1"}
	}

	repo := &mockReleaseRepo{errUpdate: errors.New("timeout")}
	rows, _, err := newUpsertService(repo).upsert(t.Context(), scraped("aespa (Karina)"), stored)
	require.Error(t, err)
	require.Equal(t, before, stored)
	require.Equal(t, before, rows, "a failed update is not kept in memory")

	repo = &mockReleaseRepo{}
	_, saved, err := newUpsertService(repo).upsert(t.Context(), scraped("aespa"), stored)
	require.NoError(t, err)
	require.True(t, saved)
	require.Empty(t, repo.updated, "nothing changed")

	rows, _, err = newUpsertService(repo).upsert(t.Context(), scraped("aespa (Karina)"), stored)
	require.NoError(t, err)
	require.Equal(t, "aespa (Karina)", repo.updated[0].DisplayArtist)
	require.Equal(t, "aespa (Karina)", rows[0].DisplayArtist)
	require.Equal(t, before, stored)
}

func TestUpsertReportsFailedDuplicateDelete(t *testing.T) {
	day := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	repo := &mockReleaseRepo{errDelete: errors.New("db down")}
	stored := []model.Release{
		{ReleaseID: 1, ArtistID: 1, Title: "A", AlbumName: "A", Date: day},
		{ReleaseID: 2, ArtistID: 1, Title: "A", AlbumName: "A", Date: day},
	}
	rows, saved, err := newUpsertService(repo).upsert(t.Context(), &model.Release{ArtistID: 1, Title: "A", AlbumName: "A", Date: day}, stored)
	require.ErrorIs(t, err, repo.errDelete)
	require.True(t, saved)
	require.Len(t, rows, 2, "a row that is still in the database stays in memory")
}

func TestUpsertDropsForeignLinks(t *testing.T) {
	repo := &mockReleaseRepo{}
	_, _, err := newUpsertService(repo).upsert(t.Context(), &model.Release{
		ArtistID: 1, Title: "A", Date: time.Now(), MV: "https://youtube.com.evil.test/watch?v=1", Spotify: "http://open.spotify.com/album/1",
	}, nil)
	require.NoError(t, err)
	require.Empty(t, repo.created[0].MV)
	require.Empty(t, repo.created[0].Spotify)
}

func scrapedSeq(rows []scraper.Release, end error) iter.Seq2[scraper.Release, error] {
	return func(yield func(scraper.Release, error) bool) {
		for _, r := range rows {
			if !yield(r, nil) {
				return
			}
		}
		if end != nil {
			yield(scraper.Release{}, end)
		}
	}
}

func TestParseReleases(t *testing.T) {
	day := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	row := func(name string) scraper.Release {
		return scraper.Release{Artist: "aespa", Title: name, AlbumName: name, Date: day, SourceURL: "https://x/" + name}
	}
	run := func(ctx context.Context, repo *mockReleaseRepo, end error, rows ...scraper.Release) (int, error) {
		artists := &activeArtists{rows: []model.Artist{{ArtistID: 1, Name: "aespa"}}}
		svc := NewReleaseService(repo, artists, nil, slog.New(slog.DiscardHandler))
		return svc.parseReleases(ctx, scrapedSeq(rows, end), day, day)
	}

	t.Run("a hidden row is not counted", func(t *testing.T) {
		n, err := run(t.Context(), &mockReleaseRepo{skipCreate: true}, nil, row("One"), row("Two"))
		require.NoError(t, err)
		require.Zero(t, n)
	})
	t.Run("stored rows are matched", func(t *testing.T) {
		repo := &mockReleaseRepo{byDateRange: []model.Release{{ReleaseID: 1, ArtistID: 1, DisplayArtist: "aespa", Title: "One", AlbumName: "One", Date: day, SourceURL: "https://x/One"}}}
		n, err := run(t.Context(), repo, nil, row("One"))
		require.NoError(t, err)
		require.Equal(t, 1, n)
		require.Empty(t, repo.created)
		require.Empty(t, repo.updated)
	})
	t.Run("one failed save does not stop the rest", func(t *testing.T) {
		down, saved := errors.New("db down"), 0
		repo := &mockReleaseRepo{errCreate: func(r *model.Release) error {
			if r.Title == "One" {
				return down
			}
			saved++
			r.ReleaseID = saved
			return nil
		}}
		n, err := run(t.Context(), repo, nil, row("One"), row("Two"))
		require.ErrorIs(t, err, down)
		require.Equal(t, 1, n)
	})
	t.Run("invalid data is not a failure", func(t *testing.T) {
		n, err := run(t.Context(), &mockReleaseRepo{}, nil, scraper.Release{Artist: "aespa", Date: day})
		require.NoError(t, err)
		require.Zero(t, n)
	})
	t.Run("cancellation is reported", func(t *testing.T) {
		n, err := run(t.Context(), &mockReleaseRepo{}, context.Canceled, row("One"))
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, 1, n)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err = run(ctx, &mockReleaseRepo{}, nil)
		require.ErrorIs(t, err, context.Canceled)
	})
}

type activeArtists struct {
	model.ArtistRepository
	rows []model.Artist
	err  func() error
}

func (a *activeArtists) GetActive(context.Context) ([]model.Artist, error) {
	if a.err != nil {
		return nil, a.err()
	}
	return a.rows, nil
}

func TestParseYearsKeepsEveryError(t *testing.T) {
	calls := 0
	artists := &activeArtists{err: func() error { calls++; return fmt.Errorf("failure %d", calls) }}
	svc := NewReleaseService(&mockReleaseRepo{}, artists, scraper.NewFetcher(nil, slog.New(slog.DiscardHandler)), slog.New(slog.DiscardHandler))
	_, err := svc.ParseReleasesForYears(t.Context(), []int{2026, 2027})
	require.ErrorContains(t, err, "year 2026: failed to get artists: failure 1")
	require.ErrorContains(t, err, "year 2027: failed to get artists: failure 2")
	require.Equal(t, err.Error(), svc.LastParse().Err)

	_, err = svc.ParseReleasesForYear(t.Context(), "20x6")
	require.Error(t, err)
	_, err = svc.ParseReleasesForMonth(t.Context(), "smarch-2026")
	require.ErrorContains(t, err, "smarch")
	_, err = svc.GetReleasesForMonth(t.Context(), "smarch", false, false)
	require.ErrorContains(t, err, "smarch")
	require.Equal(t, 2, calls)
}
