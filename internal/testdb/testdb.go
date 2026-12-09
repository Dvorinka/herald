// Package testdb gives a test its own scratch Postgres database, dropped when
// the test ends. It connects through HERALD_DATABASE_URL, whose role must be
// allowed to CREATE DATABASE (the docker compose and CI roles are). Without
// it the test fails rather than skips: a skipped test counts as a failure.
package testdb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/migrations"
)

// New returns a pool on a fresh database migrated to the latest version.
func New(t testing.TB) *pgxpool.Pool {
	t.Helper()
	pool := Empty(t)
	p, err := migrations.Provider(pool)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := p.Up(context.Background()); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	return pool
}

// Empty returns a pool on a fresh database with no migrations applied.
func Empty(t testing.TB) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("HERALD_DATABASE_URL")
	if url == "" {
		t.Fatal("HERALD_DATABASE_URL is not set. Run `just db` and copy .env.example to .env, or point it at any Postgres whose role may CREATE DATABASE.")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect to HERALD_DATABASE_URL: %v", err)
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := "herald_test_" + hex.EncodeToString(b) // ours, never user input
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		admin.Close(ctx)
		t.Fatalf("create scratch database: %v", err)
	}

	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		if _, err := admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			t.Errorf("drop scratch database %s: %v", name, err)
		}
		admin.Close(ctx)
	})
	return pool
}
