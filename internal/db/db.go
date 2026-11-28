// Package db is Atelier's PostgreSQL store (ADR-0009): the connection pool and the
// schema migrations, embedded in the binary. The schema is docs/design/schema.md.
//
// Migrations run forward only, each in its own transaction under a transaction-scoped
// advisory lock, so two Atelier processes starting at once apply each one exactly once.
// A database that has a migration this binary doesn't know is refused: old code never
// runs on a newer schema.
package db

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var embedded embed.FS

// lockKey is the advisory lock migrations take: "atelier" in ASCII, so it can't
// collide with forge's or Skald's if they share a server.
const lockKey int64 = 0x61_74_65_6c_69_65_72

// ErrNewerSchema: the database was migrated by a newer Atelier.
var ErrNewerSchema = errors.New("the database schema is newer than this Atelier; run the newer version, or restore a backup taken before the upgrade")

// Open connects to url (a postgres:// URL; the password, if any, comes from PGPASSWORD
// or a .pgpass file, never the URL) and checks the server answers.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	// Only the URL form: pgx reads anything else as keyword=value settings, which
	// config's no-password check doesn't cover (atelier-73ecfeb-F1).
	if !strings.HasPrefix(url, "postgres://") && !strings.HasPrefix(url, "postgresql://") {
		return nil, errors.New("database url: want a URL starting postgres:// or postgresql://")
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		// The parse error can quote the URL; it holds no password (config refuses one),
		// but keep the message about the shape only.
		return nil, errors.New("database url: not a valid postgres:// URL")
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("database: %w", err)
	}
	return pool, nil
}

// Describe names the server and database a URL points at, from the parsed settings
// only (user, host, port, database), for logs and errors: never the URL itself, which
// is configuration input and may hold what it shouldn't (atelier-9f46558-F1).
func Describe(url string) string {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return "an unparseable database URL"
	}
	c := cfg.ConnConfig
	return fmt.Sprintf("user=%s host=%s port=%d database=%s", c.User, c.Host, c.Port, c.Database)
}

type migration struct {
	version int
	name    string
	sql     string
}

var fileRE = regexp.MustCompile(`^([0-9]{4})_[a-z0-9_]+\.sql$`)

// load reads migrations/NNNN_name.sql from fsys. Versions must run 1, 2, 3, ... with
// no gaps or duplicates: a gap is a lost file, and would let a database skip a step.
func load(fsys fs.FS) ([]migration, error) {
	names, err := fs.Glob(fsys, "migrations/*")
	if err != nil {
		return nil, err
	}
	var ms []migration
	for i, n := range names { // fs.Glob returns names sorted
		base := path.Base(n)
		m := fileRE.FindStringSubmatch(base)
		if m == nil {
			return nil, fmt.Errorf("migration %s: want NNNN_name.sql", base)
		}
		v, _ := strconv.Atoi(m[1])
		if v != i+1 {
			return nil, fmt.Errorf("migration %s: want version %04d next", base, i+1)
		}
		b, err := fs.ReadFile(fsys, n)
		if err != nil {
			return nil, err
		}
		ms = append(ms, migration{version: v, name: base, sql: string(b)})
	}
	if len(ms) == 0 {
		return nil, errors.New("no migrations")
	}
	return ms, nil
}

// Migrate brings the database up to this binary's schema and returns how many
// migrations it applied.
func Migrate(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	ms, err := load(embedded)
	if err != nil {
		return 0, err
	}
	return migrate(ctx, pool, ms)
}

func migrate(ctx context.Context, pool *pgxpool.Pool, ms []migration) (int, error) {
	for applied := 0; ; applied++ {
		done, err := step(ctx, pool, ms)
		if err != nil || done {
			return applied, err
		}
	}
}

// step applies the next missing migration, in one transaction under the lock, and
// reports done when there is none.
func step(ctx context.Context, pool *pgxpool.Pool, ms []migration) (done bool, err error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("migrate: %w", err)
	}
	defer tx.Rollback(ctx) // after Commit, a no-op

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, lockKey); err != nil {
		return false, fmt.Errorf("migrate: lock: %w", err)
	}
	if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    integer PRIMARY KEY CHECK (version > 0),
		applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return false, fmt.Errorf("migrate: %w", err)
	}
	var top, count int
	if err := tx.QueryRow(ctx, `SELECT coalesce(max(version), 0), count(*) FROM schema_migrations`).Scan(&top, &count); err != nil {
		return false, fmt.Errorf("migrate: %w", err)
	}
	if top > len(ms) {
		return false, fmt.Errorf("migrate: database is at version %d, this Atelier knows %d: %w", top, len(ms), ErrNewerSchema)
	}
	if count != top {
		return false, fmt.Errorf("migrate: schema_migrations has %d rows up to version %d: a version is missing; fix the database by hand", count, top)
	}
	if top == len(ms) {
		return true, tx.Commit(ctx)
	}
	m := ms[top]
	if _, err := tx.Exec(ctx, m.sql); err != nil {
		return false, fmt.Errorf("migrate: %s: %w", m.name, err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, m.version); err != nil {
		return false, fmt.Errorf("migrate: %s: %w", m.name, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("migrate: %s: %w", m.name, err)
	}
	return false, nil
}
