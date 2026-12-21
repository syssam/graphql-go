package backoffice

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/syssam/velox"
	"go.uber.org/fx"

	"github.com/syssam/graphql-go/examples/backoffice/internal/service"
)

// The suite runs on SQLite by default. With BACKOFFICE_POSTGRES set to a
// server's URL it runs on PostgreSQL, each test in a database of its own,
// which is where projection, per-parent limits and the ownership filter meet
// a planner that is not SQLite's:
//
//	BACKOFFICE_POSTGRES=postgres://postgres:pass@localhost:5432/postgres?sslmode=disable go test ./...
var postgresURL = os.Getenv("BACKOFFICE_POSTGRES")

// requirePostgres is for a run whose whole point is the server: CI's
// PostgreSQL job and its local mirror set BACKOFFICE_REQUIRE_POSTGRES. The
// fallback above is silent, so with the URL unset, or set under a misspelled
// name, every test passes on SQLite and the job is green having reached no
// server. Any value turns it on; an empty one is the same as unset.
var requirePostgres = os.Getenv("BACKOFFICE_REQUIRE_POSTGRES") != ""

var databases sync.Map // test name -> [2]string{driver, dsn}

// database returns the driver and data source of t's own database, the same
// on every call within t.
func database(t testing.TB) (driver, dsn string) {
	t.Helper()
	if v, ok := databases.Load(t.Name()); ok {
		d := v.([2]string)
		return d[0], d[1]
	}
	if postgresURL == "" {
		if requirePostgres {
			t.Fatal("BACKOFFICE_REQUIRE_POSTGRES is set and BACKOFFICE_POSTGRES is empty: this test would have run on SQLite")
		}
		driver, dsn = "sqlite", "file:"+t.Name()+"?mode=memory&cache=shared&_pragma=foreign_keys(1)"
	} else {
		driver, dsn = "postgres", postgresDatabase(t)
	}
	databases.Store(t.Name(), [2]string{driver, dsn})
	return driver, dsn
}

// quoted is name as velox writes it in SQL on t's database: in backquotes
// on SQLite, in double quotes on PostgreSQL.
func quoted(t testing.TB, name string) string {
	t.Helper()
	if driver, _ := database(t); driver == "sqlite" {
		return "`" + name + "`"
	}
	return `"` + name + `"`
}

// postgresDatabase creates a database for t and drops it when t ends; it is
// registered before the app is started, so it is dropped after the app stops.
func postgresDatabase(t testing.TB) string {
	t.Helper()
	sum := sha256.Sum256([]byte(t.Name()))
	name := "backoffice_" + hex.EncodeToString(sum[:8])
	admin, err := sql.Open("pgx", postgresURL)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	for _, stmt := range []string{"DROP DATABASE IF EXISTS " + name + " WITH (FORCE)", "CREATE DATABASE " + name} {
		if _, err := admin.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	t.Cleanup(func() {
		admin, err := sql.Open("pgx", postgresURL)
		if err != nil {
			return
		}
		defer admin.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
		databases.Delete(t.Name())
	})
	u, err := url.Parse(postgresURL)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}

// testConfig is the app's Config for t: a free port and t's own database.
func testConfig(t testing.TB) Config {
	t.Helper()
	driver, dsn := database(t)
	return Config{Addr: "127.0.0.1:0", Driver: driver, DSN: dsn}
}

// openDB opens another DB on t's database, migrated and with the app's read
// rules, as NewDB opens the app's, for a test that reaches the services
// without GraphQL in front of them.
func openDB(t testing.TB, opts ...velox.Option) *velox.DB {
	t.Helper()
	driver, dsn := database(t)
	d, err := open(driver, dsn, 0, append([]velox.Option{service.ReadRules()}, opts...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.close)
	if err := migrateUp(t.Context(), driver, d.sql); err != nil {
		t.Fatal(err)
	}
	return d.db
}

// withSQL hands record the text of every statement the app's DB sends, as
// velox.WithLog logs it, once it has run.
func withSQL(record func(sql string)) fx.Option {
	return fx.Decorate(func(o DBOptions) DBOptions {
		return append(o, velox.WithLog(slog.New(sqlHandler(record))))
	})
}

// sqlHandler is a slog.Handler that keeps the sql attribute of each record.
type sqlHandler func(sql string)

func (sqlHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h sqlHandler) WithAttrs([]slog.Attr) slog.Handler     { return h }
func (h sqlHandler) WithGroup(string) slog.Handler          { return h }

func (h sqlHandler) Handle(_ context.Context, r slog.Record) error {
	r.Attrs(func(a slog.Attr) bool {
		if a.Key != "sql" {
			return true
		}
		h(a.Value.String())
		return false
	})
	return nil
}

// isRead reports whether a statement's text is a query rather than a write.
func isRead(sql string) bool {
	return strings.HasPrefix(sql, "SELECT") || strings.HasPrefix(sql, "WITH")
}

// insert writes e, which a filter does not narrow, and returns it with its
// key; it fails t on an error.
func insert[E any, PE velox.Entity[E]](t testing.TB, db *velox.DB, e PE) PE {
	t.Helper()
	if err := db.Insert[E, PE](e).Exec(t.Context()); err != nil {
		t.Fatalf("insert %T: %v", e, err)
	}
	return e
}

// get reads the row of E with key id as ctx's viewer may; it fails t on an
// error.
func get[E any, PE velox.Entity[E]](t testing.TB, ctx context.Context, db *velox.DB, id int64) *E {
	t.Helper()
	e, err := db.Query[E, PE]().Where(velox.Pred[E](velox.FieldEQ("id", id))).One(ctx)
	if err != nil {
		t.Fatalf("get %T %d: %v", e, id, err)
	}
	return e
}
