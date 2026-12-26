package storage

import (
	"context"
	"fmt"
	"gemfactory/internal/model"
	"maps"
	"slices"

	"github.com/uptrace/bun"
)

type ConfigRepository struct {
	db *bun.DB
}

func NewConfigRepository(db *bun.DB) model.ConfigRepository {
	return &ConfigRepository{db: db}
}

func (r *ConfigRepository) GetAll(ctx context.Context) ([]model.Config, error) {
	var configs []model.Config

	err := r.db.NewSelect().
		Model(&configs).
		Order("key ASC").
		Scan(ctx)

	if err != nil {
		return nil, fmt.Errorf("failed to query config: %w", err)
	}

	return configs, nil
}

func (r *ConfigRepository) Set(ctx context.Context, key, value string) error {
	return r.SetMany(ctx, map[string]string{key: value})
}

// SetMany stores all values or, on error, none of them.
func (r *ConfigRepository) SetMany(ctx context.Context, values map[string]string) error {
	if len(values) == 0 {
		return nil
	}
	// Sorted keys give concurrent writers the same lock order.
	configs := make([]model.Config, 0, len(values))
	for _, key := range slices.Sorted(maps.Keys(values)) {
		configs = append(configs, model.Config{Key: key, Value: values[key]})
	}

	err := r.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		_, err := tx.NewInsert().
			Model(&configs).
			On("CONFLICT (key) DO UPDATE").
			Set("value = EXCLUDED.value").
			Set("updated_at = CURRENT_TIMESTAMP").
			Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("failed to set config: %w", err)
	}
	return nil
}
