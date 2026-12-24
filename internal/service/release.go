package service

import (
	"context"
	"errors"
	"fmt"
	"gemfactory/internal/model"
	"gemfactory/internal/scraper"
	"iter"
	"regexp"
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
}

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

// resolveMonth splits "may" or "may-2026" into month and year; showing and scraping share it so they mean the same month.
func resolveMonth(query string, now time.Time) (month string, year int) {
	month, rawYear, _ := strings.Cut(strings.ToLower(strings.TrimSpace(query)), "-")
	if year, err := strconv.Atoi(rawYear); err == nil {
		return month, year
	}
	return month, nearestYear(model.MonthNumber(month), now)
}

func (s *ReleaseService) GetReleasesForMonth(ctx context.Context, month string, femaleOnly, maleOnly bool) (ReleaseList, error) {
	month, year := resolveMonth(month, time.Now())

	var gender string
	if femaleOnly {
		gender = "female"
	} else if maleOnly {
		gender = "male"
	}

	startDate := time.Date(year, time.Month(model.MonthNumber(month)), 1, 0, 0, 0, 0, time.UTC)
	endDate := startDate.AddDate(0, 1, -1)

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

// upsert matches release against the artist's existing rows in memory and returns the updated row set.
func (s *ReleaseService) upsert(ctx context.Context, release *model.Release, existing []model.Release) ([]model.Release, error) {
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

	release.MV = CleanLink(release.MV)
	release.Spotify = CleanLink(release.Spotify)

	// Skip placeholder releases: the site links pre-release posts to the parent album,
	// so a shorter album name for the same date adds nothing to the fuller row.
	album := strings.ToLower(strings.TrimSpace(release.AlbumName))
	for i := range existing {
		r := &existing[i]
		if r.Date.Equal(release.Date) && album != "" && len(album) < len(r.AlbumName) &&
			strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.AlbumName)), album) {
			return existing, nil
		}
	}

	match := findExisting(existing, release)
	if match == nil {
		if release.Title == "" {
			release.Title = release.AlbumName
		}
		if err := s.validateRelease(release); err != nil {
			return existing, err
		}
		if err := s.repo.Create(ctx, release); err != nil {
			return existing, err
		}
		return append(existing, *release), nil
	}

	dropPlaceholders(match)
	old := scrapedFields(match)
	for i, f := range scrapedFields(release) {
		if *f != "" {
			*old[i] = *f
		}
	}
	if release.SourceURL != "" {
		match.SourceURL = release.SourceURL
	}
	match.UpdatedAt = time.Now()

	// Merge duplicates of the updated row; merged fields must not make more rows match.
	updated := *match
	var duplicates []int
	for i := range existing {
		r := &existing[i]
		if r.ReleaseID == match.ReleaseID || !sameRelease(r, &updated) {
			continue
		}
		duplicate := *r
		dropPlaceholders(&duplicate)
		fillEmpty(match, &duplicate)
		duplicates = append(duplicates, r.ReleaseID)
	}

	// Save first: a duplicate may hold the only copy of a link.
	if err := s.repo.Update(ctx, match); err != nil {
		return existing, err
	}
	return slices.DeleteFunc(existing, func(r model.Release) bool {
		return slices.Contains(duplicates, r.ReleaseID) && s.repo.Delete(ctx, r.ReleaseID) == nil
	}), nil
}

// findExisting returns the same-date row matching release, trying the surest sign first.
func findExisting(existing []model.Release, release *model.Release) *model.Release {
	// One song on two albums from two posts is two releases.
	sameSong := func(r *model.Release) bool {
		return sameText(r.TitleTrack, release.TitleTrack) && (r.AlbumName == "" || release.AlbumName == "" || !otherPost(r, release))
	}
	for _, matchRule := range []func(r *model.Release) bool{
		func(r *model.Release) bool { return r.SourceURL != "" && r.SourceURL == release.SourceURL },
		func(r *model.Release) bool { return sameText(r.AlbumName, release.AlbumName) },
		func(r *model.Release) bool { return sameText(r.Title, release.Title) },
		func(r *model.Release) bool { return r.TitleTrack == release.TitleTrack && sameSong(r) },
		sameSong,
		func(r *model.Release) bool { return sameRelease(r, release) || sameRelease(release, r) },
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
	if !s.mu.TryLock() {
		return 0, ErrParseRunning
	}
	defer s.mu.Unlock()

	month, yearNum := resolveMonth(monthName, time.Now())
	year := strconv.Itoa(yearNum)
	s.logger.Info("Starting to parse releases", slog.String("month", monthName))
	return s.recordParse(s.parseReleases(ctx, s.scraper.ParseMonth(ctx, month, year), "month",
		"failed to parse monthly page",
		[]any{slog.String("month", month), slog.String("year", year)}))
}

func (s *ReleaseService) ParseReleasesForYear(ctx context.Context, year string) (int, error) {
	if !s.mu.TryLock() {
		return 0, ErrParseRunning
	}
	defer s.mu.Unlock()

	s.logger.Info("Starting to parse releases for year", slog.String("year", year))
	return s.recordParse(s.parseReleases(ctx, s.scraper.ParseYear(ctx, year), "year",
		"failed to parse year "+year,
		[]any{slog.String("year", year)}))
}

// parseReleases scrapes releases from the given iterator and upserts those with matched active artists.
func (s *ReleaseService) parseReleases(ctx context.Context, releases iter.Seq2[scraper.Release, error], period, scrapeErrPrefix string, endFields []any) (int, error) {
	activeArtists, err := s.artistRepo.GetActive(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get artists: %w", err)
	}

	artistObjectMap := make(map[string]*model.Artist)
	for i := range activeArtists {
		artistObjectMap[strings.ToLower(activeArtists[i].Name)] = &activeArtists[i]
	}

	// Existing rows per artist are loaded once and kept in sync as the run saves releases.
	existing := make(map[int][]model.Release)

	savedCount := 0
	for scrapedRelease, err := range releases {
		if err != nil {
			return savedCount, fmt.Errorf("%s: %w", scrapeErrPrefix, err)
		}

		artist := s.findArtist(scrapedRelease.Artist, artistObjectMap)
		if artist == nil {
			s.logger.Debug("Scraped release artist not matched in active artists",
				slog.String("artist", scrapedRelease.Artist),
				slog.String("title", scrapedRelease.Title),
				slog.String("date", scrapedRelease.Date.Format("2006-01-02")))
			continue
		}

		release := &model.Release{
			ArtistID:      artist.ArtistID,
			DisplayArtist: scrapedRelease.Artist,
			Title:         scrapedRelease.Title,
			TitleTrack:    scrapedRelease.TitleTrack,
			AlbumName:     scrapedRelease.AlbumName,
			MV:            scrapedRelease.MV,
			Spotify:       scrapedRelease.Spotify,
			SourceURL:     scrapedRelease.SourceURL,
			Date:          scrapedRelease.Date,
			IsActive:      true,
		}

		rels, loaded := existing[artist.ArtistID]
		if !loaded {
			if rels, err = s.repo.GetByArtistID(ctx, artist.ArtistID); err != nil {
				s.logger.Warn("Failed to load existing releases",
					slog.String("artist", scrapedRelease.Artist), slog.Any("error", err))
				continue
			}
		}
		rels, err = s.upsert(ctx, release, rels)
		existing[artist.ArtistID] = rels
		if err != nil {
			s.logger.Warn("Failed to save release",
				slog.String("artist", scrapedRelease.Artist),
				slog.Any("error", err))
			continue
		}

		savedCount++
	}

	s.logger.Info("Completed parsing releases for "+period, append(endFields, slog.Int("saved", savedCount))...)

	return savedCount, nil
}

func (s *ReleaseService) GetByArtist(ctx context.Context, artistName string) (ReleaseList, error) {
	releases, err := s.repo.GetByArtist(ctx, artistName)
	if err != nil {
		return ReleaseList{}, fmt.Errorf("failed to get releases for artist %s: %w", artistName, err)
	}

	return ReleaseList{Title: "Artist releases for " + artistName, Lines: releaseLines(releases)}, nil
}

var staticAliases = map[string]string{
	"tomorrow x together": "txt",
	"ichillin j":          "ichillin'",
	"ichillin' j":         "ichillin'",
}

var collabSplitter = regexp.MustCompile(`(?i)\s+(?:x|feat\.?|ft\.?|with|&)\s+|[,/]`)

func normalizeName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r >= 0x0400 {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (s *ReleaseService) findArtist(scrapedName string, artistMap map[string]*model.Artist) *model.Artist {
	raw := strings.ToLower(strings.TrimSpace(scrapedName))
	if raw == "" {
		return nil
	}

	normMap := make(map[string]*model.Artist, len(artistMap))
	for name, artist := range artistMap {
		normMap[normalizeName(name)] = artist
	}

	lookup := func(val string) *model.Artist {
		val = strings.TrimSpace(val)
		if val == "" {
			return nil
		}
		if alias, ok := staticAliases[val]; ok {
			val = alias
		}
		return normMap[normalizeName(val)]
	}

	// variants tries the name as-is, without a "(...)" / " -" suffix, and the text inside the parens.
	variants := func(name string) *model.Artist {
		if a := lookup(name); a != nil {
			return a
		}
		base := strings.TrimSpace(strings.Split(name, "(")[0])
		base = strings.TrimSpace(strings.Split(base, " -")[0])
		if a := lookup(base); a != nil {
			return a
		}
		if idx := strings.Index(name, "("); idx != -1 {
			return lookup(strings.Trim(name[idx+1:], ") "))
		}
		return nil
	}

	if a := variants(raw); a != nil {
		return a
	}
	if candidates := collabSplitter.Split(raw, -1); len(candidates) > 1 {
		for _, cand := range candidates {
			if a := variants(strings.TrimSpace(cand)); a != nil {
				return a
			}
		}
	}

	return nil
}

func (s *ReleaseService) GetTotalReleaseCount(ctx context.Context) (int, error) {
	return s.repo.GetTotalCount(ctx)
}
