package store_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestCreateProjectAndAuthenticate(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)

	p, k, key, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if p.CreatedAt.IsZero() || k.ProjectID != p.ID {
		t.Fatalf("project %+v, key %+v", p, k)
	}

	got, err := s.Authenticate(ctx, apikey.Hash(key))
	if err != nil {
		t.Fatalf("authenticate the new key: %v", err)
	}
	if got.ID != k.ID || got.ProjectSlug != "acme" || len(got.Scopes) != 1 || got.Scopes[0] != "admin" {
		t.Fatalf("authenticated as %+v, want key %s on acme with admin", got, k.ID)
	}

	var stored []byte
	var used bool
	if err := pool.QueryRow(ctx, `SELECT hash, last_used_at IS NOT NULL FROM api_keys WHERE id = $1`, k.ID).Scan(&stored, &used); err != nil {
		t.Fatal(err)
	}
	if string(stored) == key || len(stored) != 32 {
		t.Fatal("api_keys.hash must hold the SHA-256, never the key")
	}
	if !used {
		t.Fatal("last_used_at not set after authenticating")
	}
	if got.LastUsedAt == nil {
		t.Fatal("returned key must reflect the last_used_at bump")
	}

	// Within the minute the conditional update must not write again; once
	// stale it must bump, and the returned key must say so.
	var before any
	if err := pool.QueryRow(ctx, `SELECT last_used_at FROM api_keys WHERE id = $1`, k.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, apikey.Hash(key)); err != nil {
		t.Fatal(err)
	}
	var after1 any
	if err := pool.QueryRow(ctx, `SELECT last_used_at FROM api_keys WHERE id = $1`, k.ID).Scan(&after1); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(before) != fmt.Sprint(after1) {
		t.Fatalf("last_used_at bumped within the minute: %v -> %v", before, after1)
	}
	if _, err := pool.Exec(ctx, `UPDATE api_keys SET last_used_at = now() - interval '2 minutes' WHERE id = $1`, k.ID); err != nil {
		t.Fatal(err)
	}
	got, err = s.Authenticate(ctx, apikey.Hash(key))
	if err != nil {
		t.Fatal(err)
	}
	var after2 time.Time
	if err := pool.QueryRow(ctx, `SELECT last_used_at FROM api_keys WHERE id = $1`, k.ID).Scan(&after2); err != nil {
		t.Fatal(err)
	}
	if time.Since(after2) > time.Minute {
		t.Fatalf("last_used_at not bumped once stale: %v", after2)
	}
	if got.LastUsedAt == nil || time.Since(*got.LastUsedAt) > time.Minute {
		t.Fatalf("returned key not refreshed once stale: %v", got.LastUsedAt)
	}

	if _, err := s.Authenticate(ctx, apikey.Hash(key+"x")); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown key: err = %v, want ErrNotFound", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE api_keys SET revoked_at = now() WHERE id = $1`, k.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, apikey.Hash(key)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("revoked key: err = %v, want ErrNotFound", err)
	}
}

func TestCreateProjectTwice(t *testing.T) {
	ctx := context.Background()
	s := store.New(testdb.New(t))
	if _, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.CreateProject(ctx, "acme", "Acme again", []apikey.Scope{apikey.Admin}); !errors.Is(err, store.ErrExists) {
		t.Fatalf("second acme: err = %v, want ErrExists", err)
	}
}
