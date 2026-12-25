// Package testdb gives a test its own scratch Postgres database, dropped when
// the test ends. It connects through HERALD_DATABASE_URL, whose role must be
// allowed to CREATE DATABASE (the docker compose and CI roles are). Without
// it the test fails rather than skips: a skipped test counts as a failure.
package testdb

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"sort"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/migrations"
)

// Fixed advisory lock key ("HERALDTM") serializing template creation and
// CREATE DATABASE ... TEMPLATE cloning across parallel tests and binaries.
const templateLockKey int64 = 0x484552414c44544d

var (
	tmplNameOnce sync.Once
	tmplDBName   string
	tmplNameErr  error
)

func templateName() (string, error) {
	tmplNameOnce.Do(func() {
		entries, err := fs.ReadDir(migrations.FS, ".")
		if err != nil {
			tmplNameErr = err
			return
		}
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			if !e.IsDir() {
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
		h := sha256.New()
		for _, n := range names {
			b, err := fs.ReadFile(migrations.FS, n)
			if err != nil {
				tmplNameErr = err
				return
			}
			h.Write([]byte(n))
			h.Write([]byte{0})
			h.Write(b)
			h.Write([]byte{0})
		}
		tmplDBName = "herald_tmpl_" + hex.EncodeToString(h.Sum(nil))[:12]
	})
	return tmplDBName, tmplNameErr
}

// New returns a pool on a fresh database migrated to the latest version.
// It clones a schema-hash-keyed template database created once per migration
// fingerprint so hundreds of tests skip replaying every migration from zero.
func New(t testing.TB) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("HERALD_DATABASE_URL")
	if url == "" {
		t.Fatal("HERALD_DATABASE_URL is not set. Run `just db` and copy .env.example to .env, or point it at any Postgres whose role may CREATE DATABASE.")
	}
	tmpl, err := templateName()
	if err != nil {
		t.Fatalf("hash migrations: %v", err)
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect to HERALD_DATABASE_URL: %v", err)
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := "herald_test_" + hex.EncodeToString(b) // ours, never user input

	if _, err := admin.Exec(ctx, "SELECT pg_advisory_lock($1)", templateLockKey); err != nil {
		admin.Close(ctx)
		t.Fatalf("lock template db: %v", err)
	}
	unlocked := false
	unlock := func() {
		if !unlocked {
			unlocked = true
			_, _ = admin.Exec(ctx, "SELECT pg_advisory_unlock($1)", templateLockKey)
		}
	}
	defer unlock()

	var exists bool
	if err := admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", tmpl).Scan(&exists); err != nil {
		admin.Close(ctx)
		t.Fatalf("check template database: %v", err)
	}
	if !exists {
		if _, err := admin.Exec(ctx, "CREATE DATABASE "+tmpl); err != nil {
			admin.Close(ctx)
			t.Fatalf("create template database %s: %v", tmpl, err)
		}
		tcfg, err := pgxpool.ParseConfig(url)
		if err != nil {
			_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+tmpl+" WITH (FORCE)")
			admin.Close(ctx)
			t.Fatal(err)
		}
		tcfg.ConnConfig.Database = tmpl
		tcfg.MaxConns = 1
		tpool, err := pgxpool.NewWithConfig(ctx, tcfg)
		if err != nil {
			_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+tmpl+" WITH (FORCE)")
			admin.Close(ctx)
			t.Fatal(err)
		}
		p, err := migrations.Provider(tpool)
		if err != nil {
			tpool.Close()
			_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+tmpl+" WITH (FORCE)")
			admin.Close(ctx)
			t.Fatal(err)
		}
		if _, err := p.Up(ctx); err != nil {
			_ = p.Close()
			tpool.Close()
			_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+tmpl+" WITH (FORCE)")
			admin.Close(ctx)
			t.Fatalf("migrate template up: %v", err)
		}
		_ = p.Close()
		tpool.Close()
		if _, err := admin.Exec(ctx, "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()", tmpl); err != nil {
			admin.Close(ctx)
			t.Fatalf("clear template sessions: %v", err)
		}
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name+" TEMPLATE "+tmpl); err != nil {
		admin.Close(ctx)
		t.Fatalf("create scratch database from template: %v", err)
	}
	unlock()

	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		admin.Close(ctx)
		t.Fatal(err)
	}
	cfg.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		admin.Close(ctx)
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
