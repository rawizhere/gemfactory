package service

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"gemfactory/internal/model"
	"gemfactory/internal/scraper"
)

// memReleases keeps the (artist, date, source) unique index of the releases table.
type memReleases struct {
	model.ReleaseRepository
	rows   []model.Release
	nextID int
	writes int
}

func (m *memReleases) clash(r *model.Release) bool {
	return slices.ContainsFunc(m.rows, func(o model.Release) bool {
		return o.ReleaseID != r.ReleaseID && o.ArtistID == r.ArtistID && o.Date.Equal(r.Date) && o.SourceURL == r.SourceURL
	})
}

func (m *memReleases) GetByDateRange(context.Context, time.Time, time.Time) ([]model.Release, error) {
	return slices.Clone(m.rows), nil
}

func (m *memReleases) Create(_ context.Context, r *model.Release) error {
	if m.clash(r) {
		return nil
	}
	m.nextID++
	m.writes++
	r.ReleaseID = m.nextID
	m.rows = append(m.rows, *r)
	return nil
}

func (m *memReleases) Update(_ context.Context, r *model.Release) error {
	if m.clash(r) {
		return errors.New("duplicate key value violates unique constraint")
	}
	m.writes++
	m.rows[slices.IndexFunc(m.rows, func(o model.Release) bool { return o.ReleaseID == r.ReleaseID })] = *r
	return nil
}

func (m *memReleases) Delete(_ context.Context, id int) error {
	m.writes++
	m.rows = slices.DeleteFunc(m.rows, func(o model.Release) bool { return o.ReleaseID == id })
	return nil
}

// scrapedFrom turns fuzz bytes into the events of three posts with unrelated albums.
func scrapedFrom(data []byte) (out []scraper.Release) {
	pick := func(b byte, from ...string) string { return from[int(b)%len(from)] }
	for ; len(data) >= 3; data = data[3:] {
		post := int(data[0]) % 3
		album := []string{"Alpha", "Bravo", "Charlie"}[post]
		out = append(out, scraper.Release{
			Artist:     "aespa",
			AlbumName:  album,
			Title:      pick(data[1], album, "MV Release", "“Hit” Release"),
			TitleTrack: []string{"", "Hit", "Hit"}[post],
			MV:         "https://youtu.be/" + album,
			SourceURL:  "https://x/" + album,
			Date:       time.Date(2026, 5, 1+int(data[2]%2), 0, 0, 0, 0, time.UTC),
		})
	}
	return out
}

func scrape(t *testing.T, repo *memReleases, end error, rows []scraper.Release) error {
	t.Helper()
	artists := &activeArtists{rows: []model.Artist{{ArtistID: 1, Name: "aespa"}}}
	svc := NewReleaseService(repo, artists, nil, slog.New(slog.DiscardHandler))
	_, err := svc.parseReleases(t.Context(), scrapedSeq(rows, end), time.Time{}, time.Time{})
	return err
}

func state(rows []model.Release) (out []model.Release) {
	for _, r := range rows {
		r.UpdatedAt, r.Artist = time.Time{}, nil
		out = append(out, r)
	}
	return out
}

// shortcut: posts sharing an album name can still rewrite each other, fixing that needs grouping before matching.
func FuzzRescrapingWritesNothing(f *testing.F) {
	f.Add([]byte{0, 0, 0, 0, 1, 0, 1, 0, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		rows := scrapedFrom(data[:min(len(data), 27)])
		repo := &memReleases{}
		require.NoError(t, scrape(t, repo, nil, rows))
		settled, writes := state(repo.rows), repo.writes
		require.NoError(t, scrape(t, repo, nil, rows))
		require.Equal(t, settled, state(repo.rows), "%+v", rows)
		require.Equal(t, writes, repo.writes, "writes on an unchanged page: %+v", rows)
	})
}

func TestFailedScrapeDeletesNothing(t *testing.T) {
	stored := []model.Release{
		{ReleaseID: 1, ArtistID: 1, Title: "A", AlbumName: "A", Date: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)},
		{ReleaseID: 2, ArtistID: 1, Title: "A", AlbumName: "A", SourceURL: "https://x/1", Date: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)},
	}
	repo := &memReleases{rows: slices.Clone(stored)}
	require.Error(t, scrape(t, repo, errors.New("503"), nil))
	require.Equal(t, stored, repo.rows)
	require.Zero(t, repo.writes)
}

func TestSharedEventLabelKeepsBothAlbums(t *testing.T) {
	post := func(album string) scraper.Release {
		return scraper.Release{Artist: "aespa", AlbumName: album, Title: "MV Release", SourceURL: "https://x/" + album, Date: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)}
	}
	repo := &memReleases{}
	require.NoError(t, scrape(t, repo, nil, []scraper.Release{post("Alpha"), post("Bravo")}))
	require.Len(t, repo.rows, 2)
}
