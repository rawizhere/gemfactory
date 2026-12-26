package storage

import (
	"context"
	"fmt"
	"gemfactory/internal/model"
	"slices"
	"strings"
	"time"

	"github.com/uptrace/bun"
)

type ReleaseRepository struct {
	db *bun.DB
}

func NewReleaseRepository(db *bun.DB) model.ReleaseRepository {
	return &ReleaseRepository{db: db}
}

func (r *ReleaseRepository) GetAll(ctx context.Context) ([]model.Release, error) {
	var releases []model.Release
	err := r.db.NewSelect().
		Model(&releases).
		Relation("Artist").
		Order("date ASC").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to query all releases: %w", err)
	}
	return releases, nil
}

func (r *ReleaseRepository) GetByArtistID(ctx context.Context, artistID int) ([]model.Release, error) {
	var releases []model.Release
	err := r.db.NewSelect().
		Model(&releases).
		Relation("Artist").
		Where("release.artist_id = ? AND release.is_active = true", artistID).
		Order("date ASC").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to query releases by artist ID: %w", err)
	}
	return releases, nil
}

const artistSearchLimit = 500

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func escapeLike(s string) string { return likeEscaper.Replace(s) }

// GetByArtist finds active releases by part of the artist name: the newest artistSearchLimit of them, oldest first.
func (r *ReleaseRepository) GetByArtist(ctx context.Context, artistName string) ([]model.Release, error) {
	pattern := "%" + escapeLike(artistName) + "%"
	var releases []model.Release
	err := r.db.NewSelect().
		Model(&releases).
		Relation("Artist").
		Where("(artist.name ILIKE ? OR release.display_artist ILIKE ?) AND release.is_active = true", pattern, pattern).
		Order("date DESC", "release_id DESC").
		Limit(artistSearchLimit).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to query releases by artist name: %w", err)
	}
	slices.Reverse(releases)
	return releases, nil
}

func (r *ReleaseRepository) GetByDateRange(ctx context.Context, start, end time.Time) ([]model.Release, error) {
	var releases []model.Release
	err := r.db.NewSelect().
		Model(&releases).
		Relation("Artist").
		Where("date >= ? AND date <= ? AND release.is_active = true", start, end).
		Order("date ASC").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to query releases by date range: %w", err)
	}
	return releases, nil
}

func (r *ReleaseRepository) GetTotalCount(ctx context.Context) (int, error) {
	count, err := r.db.NewSelect().
		Model((*model.Release)(nil)).
		Where("is_active = true").
		Count(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to count releases: %w", err)
	}
	return int(count), nil
}

// Create inserts release and fills in its ReleaseID; the ID stays 0 when the row already exists, hidden rows included.
func (r *ReleaseRepository) Create(ctx context.Context, release *model.Release) error {
	_, err := r.db.NewInsert().
		Model(release).
		// Hidden (is_active=false) rows are not loaded for matching; keep them hidden instead of failing.
		On("CONFLICT (artist_id, date, source_url) DO NOTHING").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to create release: %w", err)
	}
	return nil
}

func (r *ReleaseRepository) Update(ctx context.Context, release *model.Release) error {
	_, err := r.db.NewUpdate().
		Model(release).
		WherePK().
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to update release: %w", err)
	}
	return nil
}

func (r *ReleaseRepository) Delete(ctx context.Context, id int) error {
	_, err := r.db.NewDelete().
		Model((*model.Release)(nil)).
		Where("release_id = ?", id).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to delete release: %w", err)
	}
	return nil
}

func (r *ReleaseRepository) DeleteByIDs(ctx context.Context, ids []int) (int, error) {
	res, err := r.db.NewDelete().
		Model((*model.Release)(nil)).
		Where("release_id IN (?)", bun.List(ids)).
		Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to delete releases by IDs: %w", err)
	}
	affected, _ := res.RowsAffected()
	return int(affected), nil
}
