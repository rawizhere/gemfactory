package service

import (
	"context"
	"gemfactory/internal/model"
	"time"
)

type mockReleaseRepo struct {
	model.ReleaseRepository

	byDateRange   []model.Release
	byArtist      []model.Release
	created       []*model.Release
	updated       []*model.Release
	deleted       []int
	errByDateRage error
	errUpdate     error
	errDelete     error
	errCreate     func(*model.Release) error
	skipCreate    bool
	rangeStart    time.Time
}

func (m *mockReleaseRepo) GetByDateRange(ctx context.Context, start, end time.Time) ([]model.Release, error) {
	m.rangeStart = start
	return m.byDateRange, m.errByDateRage
}

func (m *mockReleaseRepo) GetByArtistID(ctx context.Context, artistID int) ([]model.Release, error) {
	return m.byArtist, nil
}

func (m *mockReleaseRepo) Create(ctx context.Context, release *model.Release) error {
	if m.errCreate != nil {
		return m.errCreate(release)
	}
	if !m.skipCreate {
		m.created = append(m.created, release)
		release.ReleaseID = 1000 + len(m.created)
	}
	return nil
}

func (m *mockReleaseRepo) Update(ctx context.Context, release *model.Release) error {
	m.updated = append(m.updated, release)
	return m.errUpdate
}

func (m *mockReleaseRepo) Delete(ctx context.Context, id int) error {
	if m.errDelete != nil {
		return m.errDelete
	}
	m.deleted = append(m.deleted, id)
	return nil
}
