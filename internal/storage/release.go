package storage

import (
	"context"
	"fmt"
	"gemfactory/internal/model"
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

func (r *ReleaseRepository) GetByArtist(ctx context.Context, artistName string) ([]model.Release, error) {
	var releases []model.Release
	err := r.db.NewSelect().
		Model(&releases).
		Relation("Artist").
		Where("(artist.name ILIKE ? OR release.display_artist ILIKE ?) AND release.is_active = true", "%"+artistName+"%", "%"+artistName+"%").
		Order("date ASC").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to query releases by artist name: %w", err)
	}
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
