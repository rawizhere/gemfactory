package service

import (
	"context"
	"errors"
	"fmt"
	"gemfactory/internal/model"
	"html"
	"maps"
	"slices"
	"strings"
)

type ArtistService struct {
	repo model.ArtistRepository
}

func NewArtistService(repo model.ArtistRepository) *ArtistService {
	return &ArtistService{repo: repo}
}

// ErrArtistExists means another artist already has the name, ignoring case.
var ErrArtistExists = errors.New("already exists")

func (s *ArtistService) byNameActiveFirst(ctx context.Context) (map[string][]model.Artist, error) {
	artists, err := s.repo.GetAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get all artists: %w", err)
	}
	known := make(map[string][]model.Artist, len(artists))
	for _, a := range artists {
		key := strings.ToLower(a.Name)
		if a.IsActive {
			known[key] = append([]model.Artist{a}, known[key]...)
		} else {
			known[key] = append(known[key], a)
		}
	}
	return known, nil
}

func uniqueNames(names []string) []string {
	var out []string
	seen := make(map[string]bool, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if key := strings.ToLower(name); name != "" && !seen[key] {
			seen[key] = true
			out = append(out, name)
		}
	}
	return out
}

// Add creates the artists; known ones are reactivated and get the new gender.
func (s *ArtistService) Add(ctx context.Context, artists []string, isFemale bool) (int, error) {
	known, err := s.byNameActiveFirst(ctx)
	if err != nil {
		return 0, err
	}
	var models []model.Artist
	for _, name := range uniqueNames(artists) {
		if same := known[strings.ToLower(name)]; len(same) > 0 {
			name = same[0].Name
		}
		models = append(models, model.Artist{Name: name, Gender: model.FromBool(isFemale), IsActive: true})
	}
	if err := s.repo.Upsert(ctx, models); err != nil {
		return 0, fmt.Errorf("failed to add artists: %w", err)
	}
	return len(models), nil
}

// Import creates artists that are not known yet and returns the names it skipped.
func (s *ArtistService) Import(ctx context.Context, byGender map[model.Gender][]string) (added int, skipped []string, err error) {
	known, err := s.byNameActiveFirst(ctx)
	if err != nil {
		return 0, nil, err
	}
	skipped = []string{}
	seen := make(map[string]bool)
	var models []model.Artist
	// A name listed under several genders gets the first one in alphabetical order: female, male, mixed.
	for _, gender := range slices.Sorted(maps.Keys(byGender)) {
		for _, name := range uniqueNames(byGender[gender]) {
			key := strings.ToLower(name)
			if seen[key] {
				continue
			}
			seen[key] = true
			if len(known[key]) > 0 {
				skipped = append(skipped, name)
				continue
			}
			models = append(models, model.Artist{Name: name, Gender: gender, IsActive: true})
		}
	}
	if added, err = s.repo.InsertNew(ctx, models); err != nil {
		return 0, nil, fmt.Errorf("failed to import artists: %w", err)
	}
	return added, skipped, nil
}

// ArtistPatch lists the fields to change; nil leaves a field alone.
type ArtistPatch struct {
	Name     *string
	IsActive *bool
	Gender   *model.Gender
}

// artistPatcher is a repository that changes only the given columns, so parallel edits of other columns survive.
type artistPatcher interface {
	Patch(ctx context.Context, id int, name *string, isActive *bool, gender *model.Gender) (*model.Artist, error)
}

// Update applies the patch and returns the artist, or nil if there is none with this id.
func (s *ArtistService) Update(ctx context.Context, id int, patch ArtistPatch) (*model.Artist, error) {
	artist, err := s.repo.GetByID(ctx, id)
	if err != nil || artist == nil {
		return nil, err
	}
	if patch.Name != nil && *patch.Name != artist.Name {
		known, err := s.byNameActiveFirst(ctx)
		if err != nil {
			return nil, err
		}
		for _, other := range known[strings.ToLower(*patch.Name)] {
			if other.ArtistID != id {
				return nil, fmt.Errorf("artist %s %w", other.Name, ErrArtistExists)
			}
		}
		artist.Name = *patch.Name
	}
	if repo, ok := s.repo.(artistPatcher); ok {
		return repo.Patch(ctx, id, patch.Name, patch.IsActive, patch.Gender)
	}
	if patch.IsActive != nil {
		artist.IsActive = *patch.IsActive
	}
	if patch.Gender != nil {
		artist.Gender = *patch.Gender
	}
	return artist, s.repo.Update(ctx, artist)
}

// Deactivate turns off every spelling of the given names.
func (s *ArtistService) Deactivate(ctx context.Context, artists []string) (int, error) {
	known, err := s.byNameActiveFirst(ctx)
	if err != nil {
		return 0, err
	}
	var names []string
	for _, name := range uniqueNames(artists) {
		for _, a := range known[strings.ToLower(name)] {
			names = append(names, a.Name)
		}
	}
	return s.repo.DeactivateByNames(ctx, names)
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

// GetCounts counts the tracked artists the way ArtistList splits them.
func (s *ArtistService) GetCounts(ctx context.Context) (femaleCount, maleCount, totalCount int, err error) {
	l, err := s.Active(ctx)
	if err != nil {
		return 0, 0, 0, err
	}
	return len(l.Female), len(l.Male), len(l.Female) + len(l.Male), nil
}
