package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"log/slog"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/driver/pgdriver"
)

type Postgres struct {
	db *bun.DB
}

const (
	connectAttempts   = 10
	connectBaseDelay  = time.Second
	connectMaxDelay   = 10 * time.Second
	connectAttemptTTL = 10 * time.Second
)

func NewPostgres(ctx context.Context, databaseURL string, logger *slog.Logger) (*Postgres, error) {
	sqldb := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(databaseURL)))
	sqldb.SetMaxOpenConns(25)
	sqldb.SetMaxIdleConns(10)
	sqldb.SetConnMaxLifetime(5 * time.Minute)
	sqldb.SetConnMaxIdleTime(1 * time.Minute)

	db := bun.NewDB(sqldb, pgdialect.New())
	if logger.Enabled(ctx, slog.LevelDebug) {
		db = db.WithQueryHook(debugQueryHook{logger: logger})
	}

	err := retry(ctx, connectAttempts, connectBaseDelay, connectMaxDelay, func(attempt int) error {
		pingCtx, cancel := context.WithTimeout(ctx, connectAttemptTTL)
		defer cancel()
		err := db.PingContext(pingCtx)
		if err != nil {
			logger.Warn("Failed to connect to database", slog.Int("attempt", attempt), slog.Any("error", err))
		}
		return err
	})
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}

	logger.Info("Connected to PostgreSQL database with Bun ORM")

	if err := Migrate(ctx, sqldb, logger); err != nil {
		_ = db.Close()
		return nil, err
	}

	return &Postgres{db: db}, nil
}

func retry(ctx context.Context, attempts int, base, maxDelay time.Duration, f func(attempt int) error) error {
	var lastErr error
	delay := base
	for attempt := 1; attempt <= attempts; attempt++ {
		if lastErr = f(attempt); lastErr == nil {
			return nil
		}
		if attempt == attempts {
			break
		}
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), lastErr)
		case <-time.After(delay):
		}
		delay = min(delay*2, maxDelay)
	}
	return lastErr
}

func (p *Postgres) Close() error {
	return p.db.Close()
}

func (p *Postgres) GetDB() *bun.DB {
	return p.db
}

// Ping checks the connection with a 5 second limit.
func (p *Postgres) Ping() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return p.PingContext(ctx)
}

// PingContext checks the connection until ctx ends.
func (p *Postgres) PingContext(ctx context.Context) error {
	return p.db.PingContext(ctx)
}

type debugQueryHook struct {
	logger *slog.Logger
}

func (h debugQueryHook) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
	return ctx
}

func (h debugQueryHook) AfterQuery(_ context.Context, event *bun.QueryEvent) {
	attrs := []any{slog.String("operation", event.Operation()), slog.Duration("duration", time.Since(event.StartTime))}
	if event.IQuery != nil {
		attrs = append(attrs, slog.String("table", event.IQuery.GetTableName()))
	}
	if event.Err != nil {
		attrs = append(attrs, slog.Any("error", event.Err))
	}
	h.logger.Debug("SQL", attrs...)
}
