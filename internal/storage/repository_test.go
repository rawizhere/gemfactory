package storage

import (
	"context"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"gemfactory/internal/model"
)

func testArtists(t *testing.T, db *Postgres, suffixes ...string) (model.ArtistRepository, string, []model.Artist) {
	t.Helper()
	repo := NewArtistRepository(db.db)
	prefix := t.Name() + time.Now().Format(time.RFC3339Nano)
	var rows []model.Artist
	for _, s := range suffixes {
		rows = append(rows, model.Artist{Name: prefix + s, Gender: model.GenderFemale, IsActive: true})
	}
	n, err := repo.InsertNew(t.Context(), rows)
	require.NoError(t, err)
	require.Equal(t, len(suffixes), n)
	mine := artistsNamed(t, repo.GetAll, prefix)
	t.Cleanup(func() {
		for _, a := range mine {
			_ = repo.Delete(context.Background(), a.ArtistID)
		}
	})
	return repo, prefix, mine
}

func artistsNamed(t *testing.T, list func(context.Context) ([]model.Artist, error), prefix string) []model.Artist {
	t.Helper()
	all, err := list(t.Context())
	require.NoError(t, err)
	return slices.DeleteFunc(all, func(a model.Artist) bool { return !strings.HasPrefix(a.Name, prefix) })
}

func TestArtistRepository(t *testing.T) {
	db := testDB(t)
	repo, prefix, mine := testArtists(t, db, "b", "a")
	require.Equal(t, prefix+"a", mine[0].Name, "ordered by name")

	n, err := repo.InsertNew(t.Context(), []model.Artist{{Name: prefix + "a", Gender: model.GenderMale, IsActive: true}})
	require.NoError(t, err)
	require.Zero(t, n, "a known name is left alone")
	got, err := repo.GetByID(t.Context(), mine[0].ArtistID)
	require.NoError(t, err)
	require.Equal(t, model.GenderFemale, got.Gender)

	n, err = repo.DeactivateByNames(t.Context(), []string{prefix + "a", prefix + "none"})
	require.NoError(t, err)
	require.Equal(t, 1, n)
	n, err = repo.DeactivateByNames(t.Context(), []string{prefix + "a"})
	require.NoError(t, err)
	require.Zero(t, n, "already inactive")
	active := artistsNamed(t, repo.GetActive, prefix)
	require.Len(t, active, 1)
	require.Equal(t, prefix+"b", active[0].Name)

	require.NoError(t, repo.Upsert(t.Context(), []model.Artist{{Name: prefix + "a", Gender: model.GenderMale, IsActive: true}}))
	got, err = repo.GetByID(t.Context(), mine[0].ArtistID)
	require.NoError(t, err)
	require.True(t, got.IsActive)
	require.Equal(t, model.GenderMale, got.Gender)

	require.NoError(t, repo.Delete(t.Context(), mine[0].ArtistID))
	got, err = repo.GetByID(t.Context(), mine[0].ArtistID)
	require.NoError(t, err)
	require.Nil(t, got)

	require.NoError(t, repo.Upsert(t.Context(), nil))
	for _, empty := range []func() (int, error){
		func() (int, error) { return repo.InsertNew(t.Context(), nil) },
		func() (int, error) { return repo.DeactivateByNames(t.Context(), nil) },
	} {
		n, err = empty()
		require.NoError(t, err)
		require.Zero(t, n)
	}
}

func TestReleaseRepository(t *testing.T) {
	db := testDB(t)
	_, prefix, mine := testArtists(t, db, "x")
	repo, artist := NewReleaseRepository(db.db), mine[0]
	day := time.Date(1990, time.March, 1, 0, 0, 0, 0, time.UTC)
	add := func(offset int, url string, active bool) model.Release {
		r := model.Release{ArtistID: artist.ArtistID, Title: url, SourceURL: url, Date: day.AddDate(0, 0, offset), IsActive: true}
		require.NoError(t, repo.Create(t.Context(), &r))
		require.NotZero(t, r.ReleaseID)
		if !active {
			r.IsActive = false
			require.NoError(t, repo.Update(t.Context(), &r))
		}
		return r
	}
	late, early, hidden := add(2, "late", true), add(0, "early", true), add(1, "hidden", false)

	urls := func(rows []model.Release) (out []string) {
		for _, r := range rows {
			if r.ArtistID == artist.ArtistID {
				require.Equal(t, artist.Name, r.Artist.Name, "the artist is joined")
				out = append(out, r.SourceURL)
			}
		}
		return out
	}
	rows, err := repo.GetByDateRange(t.Context(), day, day.AddDate(0, 0, 2))
	require.NoError(t, err)
	require.Equal(t, []string{"early", "late"}, urls(rows), "both ends included, hidden left out")
	rows, err = repo.GetByDateRange(t.Context(), day.AddDate(0, 0, 1), day.AddDate(0, 0, 1))
	require.NoError(t, err)
	require.Empty(t, urls(rows))
	rows, err = repo.GetAll(t.Context())
	require.NoError(t, err)
	require.Equal(t, []string{"early", "hidden", "late"}, urls(rows), "the panel sees hidden rows")
	rows, err = repo.GetByArtist(t.Context(), strings.ToUpper(prefix))
	require.NoError(t, err)
	require.Equal(t, []string{"early", "late"}, urls(rows))

	again := model.Release{ArtistID: artist.ArtistID, Title: "again", SourceURL: hidden.SourceURL, Date: hidden.Date, IsActive: true}
	require.NoError(t, repo.Create(t.Context(), &again), "a hidden row must not fail the scrape")
	require.Zero(t, again.ReleaseID)

	count, err := repo.GetTotalCount(t.Context())
	require.NoError(t, err)
	late.Title, late.DisplayArtist = "renamed", "Solo Name"
	require.NoError(t, repo.Update(t.Context(), &late))
	rows, err = repo.GetByArtist(t.Context(), "solo nam")
	require.NoError(t, err)
	require.Contains(t, urls(rows), "late", "the display artist is searched too")

	require.NoError(t, repo.Delete(t.Context(), late.ReleaseID))
	n, err := repo.DeleteByIDs(t.Context(), []int{early.ReleaseID, hidden.ReleaseID, -1})
	require.NoError(t, err)
	require.Equal(t, 2, n)
	n, err = repo.DeleteByIDs(t.Context(), []int{})
	require.NoError(t, err)
	require.Zero(t, n)
	after, err := repo.GetTotalCount(t.Context())
	require.NoError(t, err)
	require.Equal(t, count-2, after, "only active rows are counted")
}

func TestArtistSearchKeepsTheNewest(t *testing.T) {
	db := testDB(t)
	_, prefix, mine := testArtists(t, db, "x")
	repo := NewReleaseRepository(db.db)
	day := time.Date(1990, time.January, 1, 0, 0, 0, 0, time.UTC)
	for i := range artistSearchLimit + 1 {
		require.NoError(t, repo.Create(t.Context(), &model.Release{
			ArtistID: mine[0].ArtistID, Title: "T", SourceURL: strconv.Itoa(i), Date: day.AddDate(0, 0, i), IsActive: true,
		}))
	}
	rows, err := repo.GetByArtist(t.Context(), prefix)
	require.NoError(t, err)
	require.Len(t, rows, artistSearchLimit)
	require.Equal(t, "1", rows[0].SourceURL, "oldest first, the very oldest dropped")
	require.Equal(t, strconv.Itoa(artistSearchLimit), rows[len(rows)-1].SourceURL)
}

func TestCookieRepository(t *testing.T) {
	db := testDB(t)
	repo := NewCookieRepository(db.db)
	domain := t.Name() + ".test"
	t.Cleanup(func() { _, _ = repo.Delete(context.Background(), domain) })

	got, err := repo.GetByDomain(t.Context(), domain)
	require.NoError(t, err)
	require.Nil(t, got)
	require.NoError(t, repo.Upsert(t.Context(), domain, "  one\n"))
	require.NoError(t, repo.Upsert(t.Context(), domain, "two\n"))
	got, err = repo.GetByDomain(t.Context(), domain)
	require.NoError(t, err)
	require.Equal(t, "two", got.Content)

	list, err := repo.GetAll(t.Context())
	require.NoError(t, err)
	i := slices.IndexFunc(list, func(c model.CookieSummary) bool { return c.Domain == domain })
	require.GreaterOrEqual(t, i, 0)
	require.Equal(t, got.CookieID, list[i].CookieID)
	require.False(t, list[i].CreatedAt.IsZero())
	require.False(t, list[i].UpdatedAt.Before(list[i].CreatedAt))

	n, err := repo.Delete(t.Context(), domain)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	list, err = repo.GetAll(t.Context())
	require.NoError(t, err)
	require.NotNil(t, list, "the panel gets [], not null")
}

func TestMigrateRefusesADirtySchema(t *testing.T) {
	db := testDB(t)
	_, err := db.db.ExecContext(t.Context(), "UPDATE gemfactory.schema_migrations SET dirty = true")
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = db.db.ExecContext(context.Background(), "UPDATE gemfactory.schema_migrations SET dirty = false")
	})
	err = Migrate(t.Context(), db.db.DB, slog.New(slog.DiscardHandler))
	require.ErrorContains(t, err, "failed halfway")
}
