package storage

import (
	"context"
	"fmt"
	"gemfactory/internal/model"

	"github.com/uptrace/bun"
)

type ArtistRepository struct {
	db *bun.DB
}

func NewArtistRepository(db *bun.DB) model.ArtistRepository {
	return &ArtistRepository{db: db}
}

func (r *ArtistRepository) GetByID(ctx context.Context, id int) (*model.Artist, error) {
	return one(ctx, r.db.NewSelect().Where("artist_id = ?", id), new(model.Artist), "artist by ID")
}

func (r *ArtistRepository) GetAll(ctx context.Context) ([]model.Artist, error) {
	var artists []model.Artist
	err := r.db.NewSelect().
		Model(&artists).
		Order("name ASC").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to query all artists: %w", err)
	}
	return artists, nil
}

func (r *ArtistRepository) GetActive(ctx context.Context) ([]model.Artist, error) {
	var artists []model.Artist
	err := r.db.NewSelect().
		Model(&artists).
		Where("is_active = true").
		Order("name ASC").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to query active artists: %w", err)
	}
	return artists, nil
}

// Update saves the editable columns of artist and refreshes its UpdatedAt.
func (r *ArtistRepository) Update(ctx context.Context, artist *model.Artist) error {
	_, err := r.db.NewUpdate().
		Model(artist).
		Column("name", "gender", "is_active").
		Set("updated_at = CURRENT_TIMESTAMP").
		WherePK().
		Returning("updated_at").
		Exec(ctx)

	if err != nil {
		return fmt.Errorf("failed to update artist: %w", err)
	}

	return nil
}

// Patch changes only the given (non-nil) columns and returns the resulting row, or nil if the artist does not exist.
func (r *ArtistRepository) Patch(ctx context.Context, id int, name *string, isActive *bool, gender *model.Gender) (*model.Artist, error) {
	q := r.db.NewUpdate().
		Model((*model.Artist)(nil)).
		Set("updated_at = CURRENT_TIMESTAMP").
		Where("artist_id = ?", id).
		Returning("*")
	if name != nil {
		q = q.Set("name = ?", *name)
	}
	if isActive != nil {
		q = q.Set("is_active = ?", *isActive)
	}
	if gender != nil {
		q = q.Set("gender = ?", *gender)
	}

	var rows []model.Artist
	if _, err := q.Exec(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to patch artist: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}

func (r *ArtistRepository) Delete(ctx context.Context, id int) error {
	_, err := r.db.NewDelete().
		Model((*model.Artist)(nil)).
		Where("artist_id = ?", id).
		Exec(ctx)

	if err != nil {
		return fmt.Errorf("failed to delete artist: %w", err)
	}

	return nil
}

func (r *ArtistRepository) Upsert(ctx context.Context, artists []model.Artist) error {
	if len(artists) == 0 {
		return nil
	}

	_, err := r.db.NewInsert().
		Model(&artists).
		On("CONFLICT (name) DO UPDATE").
		Set("is_active = true").
		Set("gender = EXCLUDED.gender").
		Set("updated_at = CURRENT_TIMESTAMP").
		Exec(ctx)

	if err != nil {
		return fmt.Errorf("failed to upsert artists: %w", err)
	}

	return nil
}

// InsertNew inserts artists whose name is free, leaves existing rows alone and returns how many it added.
func (r *ArtistRepository) InsertNew(ctx context.Context, artists []model.Artist) (int, error) {
	if len(artists) == 0 {
		return 0, nil
	}

	res, err := r.db.NewInsert().
		Model(&artists).
		On("CONFLICT (name) DO NOTHING").
		Returning("NULL").
		Exec(ctx)

	if err != nil {
		return 0, fmt.Errorf("failed to insert artists: %w", err)
	}

	rowsAffected, _ := res.RowsAffected()
	return int(rowsAffected), nil
}

func (r *ArtistRepository) DeactivateByNames(ctx context.Context, names []string) (int, error) {
	if len(names) == 0 {
		return 0, nil
	}

	res, err := r.db.NewUpdate().
		Model((*model.Artist)(nil)).
		Set("is_active = false").
		Set("updated_at = CURRENT_TIMESTAMP").
		Where("name IN (?)", bun.List(names)).
		Where("is_active = true").
		Exec(ctx)

	if err != nil {
		return 0, fmt.Errorf("failed to deactivate artists: %w", err)
	}

	rowsAffected, _ := res.RowsAffected()
	return int(rowsAffected), nil
}
