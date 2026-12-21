package service

import (
	"context"
	"fmt"
	"gemfactory/internal/model"
	"html"
	"slices"
	"strings"
)

type ArtistService struct {
	repo model.ArtistRepository
}

func NewArtistService(repo model.ArtistRepository) *ArtistService {
	return &ArtistService{repo: repo}
}

func (s *ArtistService) Add(ctx context.Context, artists []string, isFemale bool) (int, error) {
	if len(artists) == 0 {
		return 0, nil
	}

	var models []model.Artist
	for _, artistName := range artists {
		models = append(models, model.Artist{
			Name:     (strings.TrimSpace(artistName)),
			Gender:   model.FromBool(isFemale),
			IsActive: true,
		})
	}

	err := s.repo.Upsert(ctx, models)
	if err != nil {
		return 0, fmt.Errorf("failed to add artists: %w", err)
	}

	return len(models), nil
}

func (s *ArtistService) Deactivate(ctx context.Context, artists []string) (int, error) {
	if len(artists) == 0 {
		return 0, nil
	}

	cleanNames := make([]string, 0, len(artists))
	for _, a := range artists {
		if trimmed := strings.TrimSpace(a); trimmed != "" {
			cleanNames = append(cleanNames, trimmed)
		}
	}

	return s.repo.DeactivateByNames(ctx, cleanNames)
}

// ArtistList holds sorted artist names split by gender; mixed groups are listed as male.
type ArtistList struct {
	Female []string
	Male   []string
}

// All lists every artist, deactivated ones included.
func (s *ArtistService) All(ctx context.Context) (ArtistList, error) {
	artists, err := s.repo.GetAll(ctx)
	if err != nil {
		return ArtistList{}, fmt.Errorf("failed to get all artists: %w", err)
	}
	return newArtistList(artists), nil
}

// Active lists the tracked artists.
func (s *ArtistService) Active(ctx context.Context) (ArtistList, error) {
	artists, err := s.repo.GetActive(ctx)
	if err != nil {
		return ArtistList{}, fmt.Errorf("failed to get active artists: %w", err)
	}
	return newArtistList(artists), nil
}

func newArtistList(artists []model.Artist) ArtistList {
	var l ArtistList
	for _, a := range artists {
		if a.IsFemale() {
			l.Female = append(l.Female, a.Name)
		} else {
			l.Male = append(l.Male, a.Name)
		}
	}
	slices.Sort(l.Female)
	slices.Sort(l.Male)
	return l
}

// HTML renders the list as a Telegram message.
func (l ArtistList) HTML() string {
	names := func(list []string) string {
		if len(list) == 0 {
			return "empty"
		}
		return "<code>" + html.EscapeString(strings.Join(list, ", ")) + "</code>"
	}
	return fmt.Sprintf("<b>Female Artists:</b>\n%s\n\n<b>Male Artists:</b>\n%s\n\nTotal Artists: %d\nFemale: %d\nMale: %d",
		names(l.Female), names(l.Male), len(l.Female)+len(l.Male), len(l.Female), len(l.Male))
}

func (s *ArtistService) GetCounts(ctx context.Context) (femaleCount, maleCount, totalCount int, err error) {
	artists, err := s.repo.GetActive(ctx)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("failed to get active artists: %w", err)
	}

	for _, artist := range artists {
		switch artist.Gender {
		case model.GenderFemale:
			femaleCount++
		case model.GenderMale:
			maleCount++
		}
	}

	totalCount = femaleCount + maleCount
	return femaleCount, maleCount, totalCount, nil
}
