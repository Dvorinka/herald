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
	"errors"
	"io/fs"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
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
	pid          = os.Getpid()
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

// schemaTableList returns the public tables (excluding goose's version table)
// of the database the pool points at, sorted for deterministic comparison.
func schemaTableList(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'goose_db_version' ORDER BY tablename`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

var (
	reuseMu          sync.Mutex
	reusePool        = map[string][]string{}
	expectedByTmpl   = map[string][]string{}
	resetOrderByTmpl = map[string][]string{}
	sequencesByTmpl  = map[string][]string{}
	staleCleanupOnce sync.Once
)

// captureTemplateShape records the clean table set, FK-aware delete order
// (children before parents) and sequences of a fresh clone. Reset deletes
// rows rather than TRUNCATE: TRUNCATE rewrites every table file and fsyncs
// each one, which is slower here than cloning the database.
func captureTemplateShape(ctx context.Context, pool *pgxpool.Pool, tmpl string) error {
	tables, err := schemaTableList(ctx, pool)
	if err != nil {
		return err
	}
	rows, err := pool.Query(ctx, `
		SELECT c.conrelid::regclass::text, c.confrelid::regclass::text
		FROM pg_constraint c
		WHERE c.contype = 'f' AND c.connamespace = 'public'::regnamespace`)
	if err != nil {
		return err
	}
	parents := map[string]map[string]bool{}
	for rows.Next() {
		var child, parent string
		if err := rows.Scan(&child, &parent); err != nil {
			rows.Close()
			return err
		}
		if child == parent {
			continue
		}
		if parents[child] == nil {
			parents[child] = map[string]bool{}
		}
		parents[child][parent] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// Kahn's algorithm over child -> parent edges: a table is ready once
	// every table referencing it has already been deleted.
	tableSet := map[string]bool{}
	for _, t := range tables {
		tableSet[t] = true
	}
	waiting := map[string]int{}
	dependents := map[string][]string{}
	for child, ps := range parents {
		for parent := range ps {
			waiting[parent]++
			dependents[child] = append(dependents[child], parent)
		}
	}
	var order []string
	var ready []string
	for _, t := range tables {
		if waiting[t] == 0 {
			ready = append(ready, t)
		}
	}
	for len(ready) > 0 {
		t := ready[0]
		ready = ready[1:]
		order = append(order, t)
		for _, parent := range dependents[t] {
			waiting[parent]--
			if waiting[parent] == 0 {
				ready = append(ready, parent)
			}
		}
	}
	if len(order) != len(tables) {
		// Cycle: fall back to sorted order; tests rarely hit this and any
		// reset failure drops the database.
		order = append([]string{}, tables...)
	}
	seqRows, err := pool.Query(ctx, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public' AND c.relkind = 'S' ORDER BY c.relname`)
	if err != nil {
		return err
	}
	var seqs []string
	for seqRows.Next() {
		var s string
		if err := seqRows.Scan(&s); err != nil {
			seqRows.Close()
			return err
		}
		seqs = append(seqs, s)
	}
	seqRows.Close()
	if err := seqRows.Err(); err != nil {
		return err
	}
	reuseMu.Lock()
	expectedByTmpl[tmpl] = tables
	resetOrderByTmpl[tmpl] = order
	sequencesByTmpl[tmpl] = seqs
	reuseMu.Unlock()
	return nil
}

func processAlive(p int) bool {
	if runtime.GOOS == "windows" {
		return true
	}
	proc, err := os.FindProcess(p)
	if err != nil {
		return false
	}
	err = proc.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}

// cleanupStaleReuse drops reusable scratch databases left behind by earlier
// test processes (a killed test binary skips its cleanup). Active processes
// are left alone.
func cleanupStaleReuse(ctx context.Context, admin *pgx.Conn) {
	rows, err := admin.Query(ctx, `SELECT datname FROM pg_database WHERE datname LIKE 'herald_reuse_%'`)
	if err != nil {
		return
	}
	var names []string
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil {
			names = append(names, n)
		}
	}
	rows.Close()
	for _, n := range names {
		parts := strings.Split(n, "_")
		if len(parts) < 4 {
			continue
		}
		p, err := strconv.Atoi(parts[2])
		if err != nil || p == pid || processAlive(p) {
			continue
		}
		_, _ = admin.Exec(ctx, `DROP DATABASE IF EXISTS `+pgx.Identifier{n}.Sanitize()+` WITH (FORCE)`)
	}
}

// releaseDatabase resets a scratch database to the clean template state and
// returns it to this process's reuse pool. It reports false when the test
// changed the schema (or reset failed), in which case the caller drops it.
func releaseDatabase(ctx context.Context, url, name, tmpl string) bool {
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		return false
	}
	cfg.Database = name
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return false
	}
	defer conn.Close(ctx)

	rows, err := conn.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'goose_db_version' ORDER BY tablename`)
	if err != nil {
		return false
	}
	var tables []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			rows.Close()
			return false
		}
		tables = append(tables, t)
	}
	rows.Close()
	if rows.Err() != nil {
		return false
	}
	reuseMu.Lock()
	expected := append([]string{}, expectedByTmpl[tmpl]...)
	order := append([]string{}, resetOrderByTmpl[tmpl]...)
	seqs := append([]string{}, sequencesByTmpl[tmpl]...)
	reuseMu.Unlock()
	if len(expected) == 0 || len(expected) != len(tables) {
		return false
	}
	for i := range expected {
		if expected[i] != tables[i] {
			return false
		}
	}
	batch := &pgx.Batch{}
	for _, t := range order {
		batch.Queue("DELETE FROM " + pgx.Identifier{t}.Sanitize())
	}
	for _, s := range seqs {
		batch.Queue("SELECT setval($1::regclass, 1, false)", "public."+pgx.Identifier{s}.Sanitize())
	}
	results := conn.SendBatch(ctx, batch)
	for range len(order) + len(seqs) {
		if _, err := results.Exec(); err != nil {
			_ = results.Close()
			return false
		}
	}
	if err := results.Close(); err != nil {
		return false
	}
	reuseMu.Lock()
	reusePool[tmpl] = append(reusePool[tmpl], name)
	reuseMu.Unlock()
	return true
}

// New returns a pool on a fresh database migrated to the latest version.
// The first call in a test process clones a schema-hash-keyed template
// database created once per migration fingerprint; subsequent tests in the
// same process reuse the scratch database after it is reset (all tables
// truncated), which is far cheaper than a CREATE/DROP DATABASE per test.
// Tests that alter the schema cause that database to be dropped instead.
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
	staleCleanupOnce.Do(func() { cleanupStaleReuse(ctx, admin) })

	name := ""
	reuseMu.Lock()
	if names := reusePool[tmpl]; len(names) > 0 {
		name = names[len(names)-1]
		reusePool[tmpl] = names[:len(names)-1]
	}
	reuseMu.Unlock()

	if name == "" {
		b := make([]byte, 6)
		_, _ = rand.Read(b)
		name = "herald_reuse_" + strconv.Itoa(pid) + "_" + hex.EncodeToString(b) // ours, never user input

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
	}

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
	reuseMu.Lock()
	_, haveExpected := expectedByTmpl[tmpl]
	reuseMu.Unlock()
	if !haveExpected {
		_ = captureTemplateShape(ctx, pool, tmpl)
	}
	t.Cleanup(func() {
		pool.Close()
		if releaseDatabase(ctx, url, name, tmpl) {
			admin.Close(ctx)
			return
		}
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
