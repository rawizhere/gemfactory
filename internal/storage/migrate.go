package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"

	"log/slog"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"

	"gemfactory/migrations"
)

// migrationsTableName tracks applied migration versions.
const migrationsTableName = "schema_migrations"

const (
	// migrateTimeout bounds the whole run; it stops between migrations, never inside one.
	migrateTimeout = 5 * time.Minute
	// migrateLockTimeout must outlast the session lock_timeout, so Postgres gives up first and frees the connection.
	migrateLockTimeout = 2 * time.Minute
)

// Migrate applies the pending embedded migrations on a connection of its own, which it closes afterwards.
func Migrate(ctx context.Context, sqldb *sql.DB, logger *slog.Logger) error {
	ctx, cancel := context.WithTimeout(ctx, migrateTimeout)
	defer cancel()

	conn, err := sqldb.Conn(ctx)
	if err != nil {
		return fmt.Errorf("failed to get a migration connection: %w", err)
	}
	defer discard(conn)

	if _, err := conn.ExecContext(ctx, `SET lock_timeout = '60s'`); err != nil {
		return fmt.Errorf("failed to set the migration lock timeout: %w", err)
	}
	// Migration 000001 also creates the schema, but the migrator needs it first.
	if _, err := conn.ExecContext(ctx, `CREATE SCHEMA IF NOT EXISTS gemfactory`); err != nil {
		return fmt.Errorf("failed to ensure app schema: %w", err)
	}

	sourceDrv, err := iofs.New(migrations.FS, ".")
	if err != nil {
		return fmt.Errorf("failed to load embedded migrations: %w", err)
	}
	defer func() { _ = sourceDrv.Close() }()
	dbDrv, err := postgres.WithConnection(ctx, conn, &postgres.Config{
		SchemaName:      "gemfactory",
		MigrationsTable: migrationsTableName,
	})
	if err != nil {
		return fmt.Errorf("failed to initialize migration driver: %w", err)
	}
	m, err := migrate.NewWithInstance("iofs", sourceDrv, "postgres", dbDrv)
	if err != nil {
		return fmt.Errorf("failed to initialize migrator: %w", err)
	}
	m.Log = &slogMigrateLogger{logger: logger}
	m.LockTimeout = migrateLockTimeout

	stop := context.AfterFunc(ctx, func() { m.GracefulStop <- true })
	defer stop()

	err = m.Up()
	var dirtyErr migrate.ErrDirty
	switch {
	case errors.As(err, &dirtyErr):
		return dirtyError(dirtyErr.Version)
	case err != nil && !errors.Is(err, migrate.ErrNoChange):
		return fmt.Errorf("migrations failed: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("migrations stopped early: %w", err)
	}

	version, dirty, err := dbDrv.Version()
	if err != nil {
		return fmt.Errorf("failed to read migration version: %w", err)
	}
	if dirty {
		return dirtyError(version)
	}
	logger.Info("Database migrations up to date", slog.Int("version", version))
	return nil
}

func dirtyError(version int) error {
	return fmt.Errorf("migration %d failed halfway earlier: repair the schema, then fix gemfactory.%s by hand", version, migrationsTableName)
}

// discard closes conn for good, because migrations leave session settings such as search_path behind.
func discard(conn *sql.Conn) {
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = conn.Close()
}

type slogMigrateLogger struct{ logger *slog.Logger }

func (l *slogMigrateLogger) Printf(format string, v ...interface{}) {
	l.logger.Info(fmt.Sprintf(format, v...))
}
func (l *slogMigrateLogger) Verbose() bool {
	return l.logger.Enabled(context.Background(), slog.LevelDebug)
}
