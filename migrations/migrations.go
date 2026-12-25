// Package migrations holds herald's goose migrations, embedded in the binary.
//
// Files are named <timestamp>_<name>.sql (`just migration <name>`) so work on
// separate branches never claims the same version. Once merged, a migration
// is never edited: fix forward with a new one.
package migrations

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

//go:embed *.sql
var files embed.FS

// FS exposes the embedded migration SQL files (read-only) so test helpers
// can fingerprint the schema without duplicating the embed directive.
var FS = files

// Provider runs the embedded migrations against pool. Close it when done;
// that releases its connections back to the pool, not the pool itself.
func Provider(pool *pgxpool.Pool) (*goose.Provider, error) {
	p, err := goose.NewProvider(goose.DialectPostgres, stdlib.OpenDBFromPool(pool), files)
	if err != nil {
		return nil, fmt.Errorf("migrations: %w", err)
	}
	return p, nil
}

// latestMigrationVersion returns the highest numeric prefix among the
// embedded migration files. Parsed once; files are embedded at build time.
var latestMigrationVersion = sync.OnceValues(func() (int64, error) {
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		return 0, err
	}
	var latest int64
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		prefix, _, ok := strings.Cut(e.Name(), "_")
		if !ok {
			continue
		}
		v, err := strconv.ParseInt(prefix, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("migration %q has no numeric version prefix", e.Name())
		}
		if v > latest {
			latest = v
		}
	}
	return latest, nil
})

// Pending reports whether the database is behind the binary. It answers from
// the goose version table directly rather than rebuilding a goose provider
// on every call (readyz latency and test speed).
func Pending(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	latest, err := latestMigrationVersion()
	if err != nil {
		return false, err
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('goose_db_version') IS NOT NULL`).Scan(&exists); err != nil {
		return false, err
	}
	if !exists {
		return latest > 0, nil
	}
	var applied int64
	if err := pool.QueryRow(ctx, `SELECT COALESCE(max(version_id), 0) FROM goose_db_version WHERE is_applied`).Scan(&applied); err != nil {
		return false, err
	}
	return applied < latest, nil
}
