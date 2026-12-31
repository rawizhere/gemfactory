package storage

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"gemfactory/internal/model"
)

func testDB(t *testing.T) *Postgres {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	db, err := NewPostgres(t.Context(), dsn, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestMigrationsReturnTheirConnection(t *testing.T) {
	db := testDB(t)
	require.NoError(t, Migrate(t.Context(), db.db.DB, slog.New(slog.DiscardHandler)), "nothing left to apply")
	require.Zero(t, db.db.Stats().InUse)
	require.NoError(t, db.PingContext(t.Context()))

	var path string
	require.NoError(t, db.db.QueryRowContext(t.Context(), "SHOW search_path").Scan(&path))
	require.NotContains(t, path, "gemfactory", "the pool must not reuse the migration session")

	db.db.SetMaxOpenConns(1)
	require.NoError(t, Migrate(t.Context(), db.db.DB, slog.New(slog.DiscardHandler)))
	var lockTimeout string
	require.NoError(t, db.db.QueryRowContext(t.Context(), "SHOW lock_timeout").Scan(&lockTimeout))
	require.Equal(t, "0", lockTimeout, "the migration session settings stay out of the pool")
}

func TestConfigSetManyIsAtomic(t *testing.T) {
	db := testDB(t)
	repo := NewConfigRepository(db.db).(*ConfigRepository)
	read := func() map[string]string {
		rows, err := repo.GetAll(t.Context())
		require.NoError(t, err)
		out := map[string]string{}
		for _, r := range rows {
			out[r.Key] = r.Value
		}
		return out
	}

	require.NoError(t, repo.SetMany(t.Context(), map[string]string{"TEST_A": "1", "TEST_B": "2"}))
	require.NoError(t, repo.SetMany(t.Context(), map[string]string{"TEST_A": "3"}))
	require.Equal(t, "3", read()["TEST_A"])
	require.Equal(t, "2", read()["TEST_B"])

	require.Error(t, repo.SetMany(t.Context(), map[string]string{"TEST_A": "9", "TEST_" + strings.Repeat("X", 300): "too long a key"}))
	require.Equal(t, "3", read()["TEST_A"], "a failed batch changes nothing")
}

func TestArtistPatch(t *testing.T) {
	db := testDB(t)
	repo := NewArtistRepository(db.db).(*ArtistRepository)
	name := "Test 100%_" + time.Now().Format(time.RFC3339Nano)
	_, err := repo.InsertNew(t.Context(), []model.Artist{{Name: name, Gender: model.GenderFemale, IsActive: true}})
	require.NoError(t, err)
	artists, err := repo.GetAll(t.Context())
	require.NoError(t, err)
	var a model.Artist
	for _, row := range artists {
		if row.Name == name {
			a = row
		}
	}
	require.NotZero(t, a.ArtistID)
	t.Cleanup(func() { _ = repo.Delete(context.Background(), a.ArtistID) })

	mixed := model.GenderMixed
	got, err := repo.Patch(t.Context(), a.ArtistID, nil, nil, &mixed)
	require.NoError(t, err)
	require.Equal(t, model.GenderMixed, got.Gender)
	require.True(t, got.UpdatedAt.After(a.UpdatedAt))
	require.Equal(t, a.CreatedAt, got.CreatedAt)

	off := false
	got, err = repo.Patch(t.Context(), a.ArtistID, nil, &off, nil)
	require.NoError(t, err)
	require.False(t, got.IsActive)
	require.Equal(t, model.GenderMixed, got.Gender)
	got, err = repo.Patch(t.Context(), -1, nil, &off, nil)
	require.NoError(t, err)
	require.Nil(t, got)

	releases := NewReleaseRepository(db.db)
	rel := model.Release{ArtistID: a.ArtistID, Title: "T", SourceURL: "https://x.test/1", Date: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), IsActive: true}
	first, second := rel, rel
	require.NoError(t, releases.Create(t.Context(), &first))
	require.NotZero(t, first.ReleaseID)
	require.NoError(t, releases.Create(t.Context(), &second))
	require.Zero(t, second.ReleaseID, "a skipped insert reports no ID")

	found, err := releases.GetByArtist(t.Context(), "100%_")
	require.NoError(t, err)
	require.Len(t, found, 1)
	found, err = releases.GetByArtist(t.Context(), "est_100")
	require.NoError(t, err)
	require.Empty(t, found, "_ is not a wildcard")
}
