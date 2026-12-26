package web

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"log/slog"

	"github.com/stretchr/testify/require"

	"gemfactory/internal/model"
	"gemfactory/internal/service"
)

type stubArtists struct {
	model.ArtistRepository
	byID map[int]*model.Artist
}

func (s *stubArtists) GetByID(_ context.Context, id int) (*model.Artist, error) {
	return s.byID[id], nil
}

func (s *stubArtists) GetAll(context.Context) ([]model.Artist, error) {
	var out []model.Artist
	for _, a := range s.byID {
		out = append(out, *a)
	}
	return out, nil
}

func (s *stubArtists) Patch(_ context.Context, id int, name *string, _ *bool, _ *model.Gender) (*model.Artist, error) {
	a := s.byID[id]
	if name != nil {
		a.Name = *name
	}
	return a, nil
}

func renameArtist(s *Server, id, name string) int {
	req := httptest.NewRequest("PATCH", "/api/artists/"+id, strings.NewReader(`{"name":"`+name+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	s.updateArtist(rec, req)
	return rec.Code
}

func TestUpdateArtistRename(t *testing.T) {
	repo := &stubArtists{byID: map[int]*model.Artist{
		1: {ArtistID: 1, Name: "ive"},
		2: {ArtistID: 2, Name: "ITZY"},
	}}
	s := &Server{logger: slog.New(slog.DiscardHandler), Deps: Deps{ArtistSvc: service.NewArtistService(repo)}}

	require.Equal(t, 409, renameArtist(s, "1", "itzy"), "name taken by another artist")
	require.Equal(t, "ive", repo.byID[1].Name)

	require.Equal(t, 404, renameArtist(s, "3", "LOONA"))
	require.Equal(t, 200, renameArtist(s, "1", "IVE"), "case change of the same artist")
	require.Equal(t, "IVE", repo.byID[1].Name)
}
