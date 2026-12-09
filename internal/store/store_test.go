package store_test

import (
	"context"
	"errors"
	"testing"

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
