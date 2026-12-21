package backoffice

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"math"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/syssam/velox"
	"github.com/syssam/velox/migrate"
	"github.com/syssam/velox/veloxpgx"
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

// defaultMaxConns bounds the pool when Config.MaxConns is zero. A replica
// holds this many connections to the database at most, so it is sized
// against the database's own limit divided by the replica count, not against
// the request rate.
const defaultMaxConns = 20

// idleTime is how long an idle connection stays in the pool, so that the
// pool returns to the database after a burst.
const idleTime = 5 * time.Minute

// poolSize is maxConns, or defaultMaxConns when it is zero or less.
func poolSize(maxConns int) int {
	if maxConns <= 0 {
		return defaultMaxConns
	}
	return maxConns
}

// configurePool keeps as many connections idle as may be open. database/sql
// keeps two by default, so under load every request past the second opened a
// connection and closed it again: on PostgreSQL through database/sql, whose
// SCRAM handshake hashes the password on every connect, that was 9% of a
// replica's CPU (BenchmarkOrderHistoryPageParallel). PostgreSQL now runs on a
// pgx pool, which keeps every idle connection until idleTime; SQLite still
// runs on database/sql.
func configurePool(db *sql.DB, maxConns int) {
	n := poolSize(maxConns)
	db.SetMaxOpenConns(n)
	db.SetMaxIdleConns(n)
	db.SetConnMaxIdleTime(idleTime)
}

// openedDB is an open velox DB with the *sql.DB its migrations take, and
// close, which releases both.
type openedDB struct {
	db    *velox.DB
	sql   *sql.DB
	close func()
}

// open opens driver's database at dsn with opts. SQLite runs on
// database/sql. PostgreSQL runs on a pgx pool through veloxpgx, velox's path
// on pgx's native protocol, and its migrations on a *sql.DB over the same
// pool. Neither connects until the first statement.
func open(driver, dsn string, maxConns int, opts []velox.Option) (openedDB, error) {
	switch driver {
	case "sqlite":
		sqlDB, err := sql.Open("sqlite", dsn)
		if err != nil {
			return openedDB{}, err
		}
		configurePool(sqlDB, maxConns)
		return openedDB{velox.Open(velox.SQLite, sqlDB, opts...), sqlDB, func() { _ = sqlDB.Close() }}, nil
	case "postgres":
		cfg, err := pgxpool.ParseConfig(dsn)
		if err != nil {
			return openedDB{}, err
		}
		cfg.MaxConns = int32(min(poolSize(maxConns), math.MaxInt32))
		cfg.MaxConnIdleTime = idleTime
		pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
		if err != nil {
			return openedDB{}, err
		}
		// Closing the *sql.DB leaves the pool open, so close closes both.
		sqlDB := stdlib.OpenDBFromPool(pool)
		return openedDB{veloxpgx.Open(pool, opts...), sqlDB, func() { _ = sqlDB.Close(); pool.Close() }}, nil
	}
	return openedDB{}, fmt.Errorf("unknown driver %q; use sqlite or postgres", driver)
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
	opts := append([]velox.Option{service.ReadRules()}, extra...)
	d, err := open(driver, cfg.DSN, cfg.MaxConns, append(opts, tracingDBOptions(tr)...))
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	lc.Append(fx.Hook{
		OnStart: func(ctx context.Context) error {
			return migrateUp(ctx, driver, d.sql)
		},
		OnStop: func(context.Context) error {
			d.close()
			return nil
		},
	})
	return d.db, nil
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
