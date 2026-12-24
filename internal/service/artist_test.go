package service

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"gemfactory/internal/model"
)

// memArtists keeps artists like the table does: names are unique with case.
type memArtists struct {
	model.ArtistRepository
	rows []model.Artist
}

func (m *memArtists) GetAll(context.Context) ([]model.Artist, error) {
	return slices.Clone(m.rows), nil
}

func (m *memArtists) Upsert(_ context.Context, artists []model.Artist) error {
	for _, a := range artists {
		if i := slices.IndexFunc(m.rows, func(r model.Artist) bool { return r.Name == a.Name }); i >= 0 {
			m.rows[i].Gender, m.rows[i].IsActive = a.Gender, a.IsActive
		} else {
			m.rows = append(m.rows, a)
		}
	}
	return nil
}

func (m *memArtists) InsertNew(_ context.Context, artists []model.Artist) (int, error) {
	n := 0
	for _, a := range artists {
		if !slices.ContainsFunc(m.rows, func(r model.Artist) bool { return r.Name == a.Name }) {
			m.rows = append(m.rows, a)
			n++
		}
	}
	return n, nil
}

func (m *memArtists) DeactivateByNames(_ context.Context, names []string) (int, error) {
	n := 0
	for i := range m.rows {
		if m.rows[i].IsActive && slices.Contains(names, m.rows[i].Name) {
			m.rows[i].IsActive = false
			n++
		}
	}
	return n, nil
}

func TestArtistNamesIgnoreCase(t *testing.T) {
	ctx := context.Background()
	repo := &memArtists{rows: []model.Artist{{Name: "IVE", Gender: model.GenderMale}}}
	svc := NewArtistService(repo)

	n, err := svc.Add(ctx, []string{"ive", " Ive ", "ITZY", ""}, true)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	require.Equal(t, []model.Artist{
		{Name: "IVE", Gender: model.GenderFemale, IsActive: true},
		{Name: "ITZY", Gender: model.GenderFemale, IsActive: true},
	}, repo.rows, "the known artist is reactivated, not copied")

	added, skipped, err := svc.Import(ctx, map[model.Gender][]string{model.GenderMale: {"itzy", "TXT", "txt"}})
	require.NoError(t, err)
	require.Equal(t, 1, added)
	require.Equal(t, []string{"itzy"}, skipped)
	require.Equal(t, model.GenderFemale, repo.rows[1].Gender, "import leaves known artists alone")

	n, err = svc.Deactivate(ctx, []string{"itzy", "unknown"})
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.False(t, repo.rows[1].IsActive)
}
