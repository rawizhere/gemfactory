package service

import (
	"context"
	"errors"
	"fmt"
	"gemfactory/internal/model"
	"gemfactory/internal/scraper"
	"iter"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"log/slog"
)

type ReleaseService struct {
	repo       model.ReleaseRepository
	artistRepo model.ArtistRepository
	scraper    *scraper.Fetcher
	logger     *slog.Logger
	mu         sync.Mutex
	lastParse  atomic.Pointer[ParseResult]
	loc        *time.Location // nil means the process time zone
}

// SetLocation sets the time zone that decides the current month; call it before the service is used.
func (s *ReleaseService) SetLocation(loc *time.Location) { s.loc = loc }

func (s *ReleaseService) now() time.Time {
	if s.loc == nil {
		return time.Now()
	}
	return time.Now().In(s.loc)
}

// errInvalidRelease marks scraped data that cannot be stored, as opposed to a database failure.
var errInvalidRelease = errors.New("invalid release")

// ErrParseRunning means another scraper run holds the lock; the new run did nothing.
var ErrParseRunning = errors.New("a release scrape is already running")

// ParseResult is the outcome of the latest scraper run, shown in the web panel header.
type ParseResult struct {
	At  time.Time
	Err string // empty on success
}

// LastParse returns the latest scraper run since startup, or nil before the first one.
func (s *ReleaseService) LastParse() *ParseResult {
	return s.lastParse.Load()
}

func (s *ReleaseService) recordParse(n int, err error) (int, error) {
	res := &ParseResult{At: time.Now()}
	if err != nil {
		res.Err = err.Error()
	}
	s.lastParse.Store(res)
	return n, err
}

func NewReleaseService(repo model.ReleaseRepository, artistRepo model.ArtistRepository, scraper *scraper.Fetcher, logger *slog.Logger) *ReleaseService {
	return &ReleaseService{
		repo:       repo,
		artistRepo: artistRepo,
		scraper:    scraper,
		logger:     logger,
	}
}

// nearestYear picks the year for a month given without one: January in December is next year, December in January is last year.
func nearestYear(month int, now time.Time) int {
	switch {
	case now.Month() == time.December && month == 1:
		return now.Year() + 1
	case now.Month() == time.January && month == 12:
		return now.Year() - 1
	}
	return now.Year()
}

func resolveMonth(query string, now time.Time) (month string, year int) {
	month, rawYear, _ := strings.Cut(strings.ToLower(strings.TrimSpace(query)), "-")
	if year, err := strconv.Atoi(rawYear); err == nil {
		return month, year
	}
	return month, nearestYear(model.MonthNumber(month), now)
}

// monthRange returns the first and last day of a month given by its English name.
func monthRange(month string, year int) (start, end time.Time, err error) {
	number := model.MonthNumber(month)
	if number == 0 || year <= 0 {
		return start, end, fmt.Errorf("invalid month %q of year %d", month, year)
	}
	start = time.Date(year, time.Month(number), 1, 0, 0, 0, 0, time.UTC)
	return start, start.AddDate(0, 1, -1), nil
}

func (s *ReleaseService) GetReleasesForMonth(ctx context.Context, month string, femaleOnly, maleOnly bool) (ReleaseList, error) {
	month, year := resolveMonth(month, s.now())
	startDate, endDate, err := monthRange(month, year)
	if err != nil {
		return ReleaseList{}, err
	}

	var gender string
	if femaleOnly {
		gender = "female"
	} else if maleOnly {
		gender = "male"
	}

	allReleases, err := s.repo.GetByDateRange(ctx, startDate, endDate)
	if err != nil {
		return ReleaseList{}, fmt.Errorf("failed to get releases for %s: %w", month, err)
	}

	var releases []model.Release
	for _, release := range allReleases {
		if gender == "" || (release.Artist != nil && strings.ToLower(string(release.Artist.Gender)) == gender) {
			releases = append(releases, release)
		}
	}

	return ReleaseList{
		Title: fmt.Sprintf("Releases for %s %d", startDate.Month(), year),
		Lines: releaseLines(releases),
	}, nil
}

var genericTitles = []string{
	"youtube", "official audio", "music video", "mv release",
	"jyp entertainment official youtube", "official youtube",
	"mv", "audio", "video",
}

// upsert matches release against the artist's existing rows in memory and returns the resulting rows, leaving existing as it was.
// found is false when the release was dropped: a placeholder, or a row the database already has hidden.
func (s *ReleaseService) upsert(ctx context.Context, release *model.Release, existing []model.Release) (rows []model.Release, found bool, err error) {
	release.Title = CleanReleaseTitle(release.Title)
	release.AlbumName = CleanReleaseTitle(release.AlbumName)
	release.TitleTrack = CleanReleaseTitle(release.TitleTrack)
	dropPlaceholders(release)

	titleLower := strings.ToLower(release.TitleTrack)
	for _, generic := range genericTitles {
		if strings.Contains(titleLower, generic) {
			release.TitleTrack = ""
			break
		}
	}

	release.MV = linkTo(CleanLink(release.MV), mvHosts)
	release.Spotify = linkTo(release.Spotify, spotifyHosts)

	match := findExisting(existing, release)
	if match == nil || !samePost(match, release) && !sameText(match.AlbumName, release.AlbumName) {
		if slices.ContainsFunc(existing, func(r model.Release) bool { return isPlaceholderFor(release, &r) }) {
			return existing, false, nil
		}
	}
	if match == nil {
		return s.insert(ctx, release, existing)
	}

	merged := *match
	dropPlaceholders(&merged)
	fields := mergedFields(&merged)
	for i, f := range mergedFields(release) {
		if *f != "" {
			*fields[i] = *f
		}
	}
	if release.SourceURL != "" {
		merged.SourceURL = release.SourceURL
	}
	if release.DisplayArtist != "" {
		merged.DisplayArtist = release.DisplayArtist
	}

	identity := merged
	var duplicates []int
	for i := range existing {
		if existing[i].ReleaseID == match.ReleaseID || !isDuplicateOf(&existing[i], &identity) {
			continue
		}
		duplicate := existing[i]
		dropPlaceholders(&duplicate)
		fillEmpty(&merged, &duplicate)
		duplicates = append(duplicates, duplicate.ReleaseID)
	}

	if !sameContent(&merged, match) {
		merged.UpdatedAt = time.Now()
		if err := s.repo.Update(ctx, &merged); err != nil {
			return existing, false, err
		}
	}

	var deleteErrs []error
	for _, r := range existing {
		if slices.Contains(duplicates, r.ReleaseID) {
			err := s.repo.Delete(ctx, r.ReleaseID)
			if err == nil {
				continue
			}
			deleteErrs = append(deleteErrs, err)
		}
		if r.ReleaseID == merged.ReleaseID {
			r = merged
		}
		rows = append(rows, r)
	}
	return rows, true, errors.Join(deleteErrs...)
}

func (s *ReleaseService) insert(ctx context.Context, release *model.Release, existing []model.Release) ([]model.Release, bool, error) {
	if release.Title == "" {
		release.Title = release.AlbumName
	}
	if err := s.validateRelease(release); err != nil {
		return existing, false, fmt.Errorf("%w: %w", errInvalidRelease, err)
	}
	if err := s.repo.Create(ctx, release); err != nil {
		return existing, false, err
	}
	if release.ReleaseID == 0 {
		return existing, false, nil
	}
	return append(slices.Clone(existing), *release), true, nil
}

func findExisting(existing []model.Release, release *model.Release) *model.Release {
	sameSong := func(r *model.Release) bool {
		return sameText(r.TitleTrack, release.TitleTrack) && (r.AlbumName == "" || release.AlbumName == "" || !otherPost(r, release))
	}
	for _, matchRule := range []func(r *model.Release) bool{
		func(r *model.Release) bool { return r.SourceURL != "" && r.SourceURL == release.SourceURL },
		func(r *model.Release) bool { return sameText(r.AlbumName, release.AlbumName) },
		func(r *model.Release) bool { return sameText(r.Title, release.Title) },
		func(r *model.Release) bool { return r.TitleTrack == release.TitleTrack && sameSong(r) },
		sameSong,
		func(r *model.Release) bool { return isDuplicateOf(r, release) || isDuplicateOf(release, r) },
	} {
		for i := range existing {
			if r := &existing[i]; r.Date.Equal(release.Date) && matchRule(r) {
				return r
			}
		}
	}
	return nil
}

func (s *ReleaseService) validateRelease(release *model.Release) error {
	if release == nil {
		return fmt.Errorf("release cannot be nil")
	}
	if release.ArtistID <= 0 {
		return fmt.Errorf("artist_id is required")
	}
	if strings.TrimSpace(release.Title) == "" {
		return fmt.Errorf("title is required")
	}
	if release.Date.IsZero() {
		return fmt.Errorf("date is required")
	}
	return nil
}

func (s *ReleaseService) ParseReleasesForMonth(ctx context.Context, monthName string) (int, error) {
	month, year := resolveMonth(monthName, s.now())
	start, end, err := monthRange(month, year)
	if err != nil {
		return 0, err
	}
	if !s.mu.TryLock() {
		return 0, ErrParseRunning
	}
	defer s.mu.Unlock()

	n, err := s.parseReleases(ctx, s.scraper.ParseMonth(ctx, month, strconv.Itoa(year)), start, end)
	if err != nil {
		err = fmt.Errorf("failed to parse %s %d: %w", month, year, err)
	}
	return s.recordParse(n, err)
}

func (s *ReleaseService) ParseReleasesForYear(ctx context.Context, year string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(year))
	if err != nil {
		return 0, fmt.Errorf("invalid year: %q", year)
	}
	return s.ParseReleasesForYears(ctx, []int{n})
}

// ParseReleasesForYears scrapes the years as one run: a failed year does not stop the next one, and LastParse covers all of them.
func (s *ReleaseService) ParseReleasesForYears(ctx context.Context, years []int) (int, error) {
	for _, year := range years {
		if year <= 0 {
			return 0, fmt.Errorf("invalid year: %d", year)
		}
	}
	if !s.mu.TryLock() {
		return 0, ErrParseRunning
	}
	defer s.mu.Unlock()

	total := 0
	var errs []error
	for _, year := range years {
		start := time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC)
		n, err := s.parseReleases(ctx, s.scraper.ParseYear(ctx, strconv.Itoa(year)), start, start.AddDate(1, 0, -1))
		total += n
		if err != nil {
			errs = append(errs, fmt.Errorf("failed to parse year %d: %w", year, err))
		}
		if ctx.Err() != nil {
			break
		}
	}
	return s.recordParse(total, errors.Join(errs...))
}

// parseReleases saves the scraped releases of active artists. All of them must fall between start and end, both inclusive.
func (s *ReleaseService) parseReleases(ctx context.Context, releases iter.Seq2[scraper.Release, error], start, end time.Time) (int, error) {
	period := []any{slog.String("from", start.Format(time.DateOnly)), slog.String("to", end.Format(time.DateOnly))}
	s.logger.Info("Starting to parse releases", period...)

	activeArtists, err := s.artistRepo.GetActive(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get artists: %w", err)
	}
	artists := newArtistIndex(activeArtists)

	stored, err := s.repo.GetByDateRange(ctx, start, end)
	if err != nil {
		return 0, fmt.Errorf("failed to load existing releases: %w", err)
	}
	// Rows per artist stay in sync as the run saves releases.
	existing := make(map[int][]model.Release)
	for _, r := range stored {
		existing[r.ArtistID] = append(existing[r.ArtistID], r)
	}

	found, failed := 0, 0
	var firstErr error
	for scraped, err := range releases {
		if err != nil {
			return found, errors.Join(err, firstErr)
		}

		artist := artists.find(scraped.Artist)
		if artist == nil {
			s.logger.Debug("Scraped release artist not matched in active artists",
				slog.String("artist", scraped.Artist),
				slog.String("title", scraped.Title),
				slog.String("date", scraped.Date.Format(time.DateOnly)))
			continue
		}

		rows, ok, err := s.upsert(ctx, &model.Release{
			ArtistID:      artist.ArtistID,
			DisplayArtist: scraped.Artist,
			Title:         scraped.Title,
			TitleTrack:    scraped.TitleTrack,
			AlbumName:     scraped.AlbumName,
			MV:            scraped.MV,
			Spotify:       scraped.Spotify,
			SourceURL:     scraped.SourceURL,
			Date:          scraped.Date,
			IsActive:      true,
		}, existing[artist.ArtistID])
		existing[artist.ArtistID] = rows
		if ok {
			found++
		}
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			return found, ctx.Err()
		}
		s.logger.Warn("Failed to save release", slog.String("artist", scraped.Artist), slog.Any("error", err))
		if !errors.Is(err, errInvalidRelease) {
			failed++
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return found, err
	}
	if failed > 0 {
		return found, fmt.Errorf("%d releases were not saved, first error: %w", failed, firstErr)
	}

	s.logger.Info("Completed parsing releases", append(period, slog.Int("found", found))...)
	return found, nil
}

func (s *ReleaseService) GetByArtist(ctx context.Context, artistName string) (ReleaseList, error) {
	releases, err := s.repo.GetByArtist(ctx, artistName)
	if err != nil {
		return ReleaseList{}, fmt.Errorf("failed to get releases for artist %s: %w", artistName, err)
	}

	return ReleaseList{Title: "Artist releases for " + artistName, Lines: releaseLines(releases)}, nil
}

func (s *ReleaseService) GetTotalReleaseCount(ctx context.Context) (int, error) {
	return s.repo.GetTotalCount(ctx)
}
