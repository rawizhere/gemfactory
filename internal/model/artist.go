package model

import (
	"context"
	"time"

	"github.com/uptrace/bun"
)

type Artist struct {
	bun.BaseModel `bun:"table:gemfactory.artists"`

	ArtistID  int       `bun:"artist_id,pk,autoincrement" json:"artist_id"`
	Name      string    `bun:"name,unique,notnull" json:"name"`
	Gender    Gender    `bun:"gender,notnull" json:"gender"`
	IsActive  bool      `bun:"is_active,notnull,default:true" json:"is_active"`
	CreatedAt time.Time `bun:"created_at,notnull,default:current_timestamp" json:"created_at"`
	UpdatedAt time.Time `bun:"updated_at,notnull,default:current_timestamp" json:"updated_at"`

	Releases []Release `bun:"rel:has-many,join:artist_id=artist_id" json:"releases,omitempty"`
}

func (a *Artist) IsFemale() bool {
	return a.Gender == GenderFemale
}

type ArtistRepository interface {
	GetByID(ctx context.Context, id int) (*Artist, error)
	GetAll(ctx context.Context) ([]Artist, error)
	GetActive(ctx context.Context) ([]Artist, error)
	// Patch changes only the given (non-nil) columns, so parallel edits of other columns survive; it returns nil if there is no such artist.
	Patch(ctx context.Context, id int, name *string, isActive *bool, gender *Gender) (*Artist, error)
	Delete(ctx context.Context, id int) error
	Upsert(ctx context.Context, artists []Artist) error
	InsertNew(ctx context.Context, artists []Artist) (int, error)
	DeactivateByNames(ctx context.Context, names []string) (int, error)
}
