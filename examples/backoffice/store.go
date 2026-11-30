package backoffice

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"time"

	_ "github.com/lib/pq" // registers "postgres", one of the two Config.Driver values
	"github.com/syssam/velox"
	"github.com/syssam/velox/migrate"
	"go.uber.org/fx"
	_ "modernc.org/sqlite" // registers "sqlite", the default

	"github.com/syssam/graphql-go/examples/backoffice/internal/service"
)

// migrations holds one directory per dialect, each written by
//
//	go tool velox-gen migrate diff -dir migrations/<dialect> -dialect <dialect> -name <what> ./schema
//
// after a change to schema/, and checked by velox.sum. The tables are never
// made from the schema at start-up: a deployed database moves only by a
// reviewed file.
//
//go:embed migrations
var migrations embed.FS

// dialects maps each Config.Driver to velox's dialect and its migrations.
var dialects = map[string]velox.Dialect{"sqlite": velox.SQLite, "postgres": velox.Postgres}

// defaultMaxConns bounds the pool when Config.MaxConns is zero. A replica
// holds this many connections to the database at most, so it is sized
// against the database's own limit divided by the replica count, not against
// the request rate.
const defaultMaxConns = 20

// configurePool keeps as many connections idle as may be open. database/sql
// keeps two by default, so under load every request past the second opened a
// connection and closed it again: on PostgreSQL, whose SCRAM handshake hashes
// the password on every connect, that was 9% of a replica's CPU
// (BenchmarkOrderHistoryPageParallel). ConnMaxIdleTime still returns the
// pool to the database after a burst.
func configurePool(db *sql.DB, maxConns int) {
	if maxConns <= 0 {
		maxConns = defaultMaxConns
	}
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(maxConns)
	db.SetConnMaxIdleTime(5 * time.Minute)
}

// DBOptions are velox options the DB is opened with after the app's own.
// The app supplies none; a test decorates it, to log the statements a
// request sends.
type DBOptions []velox.Option

// NewDB opens the database, with the services' read rules
// (service.ReadRules) on every statement. The migrations run in OnStart
// rather than here because they do I/O, and a start hook is given a context
// that fx cancels at its start timeout where a constructor is given none.
func NewDB(lc fx.Lifecycle, cfg Config, tr Tracing, extra DBOptions) (*velox.DB, error) {
	driver := cfg.Driver
	if driver == "" {
		driver = "sqlite"
	}
	dialect, ok := dialects[driver]
	if !ok {
		return nil, fmt.Errorf("open database: unknown driver %q; use sqlite or postgres", driver)
	}
	sqlDB, err := openSQL(driver, cfg.DSN, tr)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	configurePool(sqlDB, cfg.MaxConns)
	db := velox.Open(dialect, sqlDB, append([]velox.Option{service.ReadRules()}, extra...)...)
	lc.Append(fx.Hook{
		OnStart: func(ctx context.Context) error {
			return migrateUp(ctx, driver, sqlDB)
		},
		OnStop: func(context.Context) error { return sqlDB.Close() },
	})
	return db, nil
}

// migrateUp applies driver's pending migrations to sqlDB.
func migrateUp(ctx context.Context, driver string, sqlDB *sql.DB) error {
	dir, err := fs.Sub(migrations, "migrations/"+driver)
	if err != nil {
		return err
	}
	if _, err := migrate.Up(ctx, sqlDB, dir); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	return nil
}
