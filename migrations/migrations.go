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

// Pending reports whether the database is behind the binary.
func Pending(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	p, err := Provider(pool)
	if err != nil {
		return false, err
	}
	defer p.Close()
	return p.HasPending(ctx)
}
