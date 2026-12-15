package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestOIDCIdentityBindingSurvivesEmailReassignment(t *testing.T) {
	ctx := context.Background()
	s := store.New(testdb.New(t))
	a, err := s.CreateOIDCUser(ctx, "A", "a@example.com", "hash-a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateOIDCUser(ctx, "B", "b@example.com", "hash-b")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BindOIDCIdentity(ctx, a.ID, "https://issuer.example", "sub-1", "a@example.com"); err != nil {
		t.Fatal(err)
	}
	// The IdP reassigns a@example.com to B; sub-1 still resolves to A.
	if _, err := s.BindOIDCIdentity(ctx, a.ID, "https://issuer.example", "sub-1", "a@example.com"); err != nil {
		t.Fatalf("repeat bind (login refresh): %v", err)
	}
	got, err := s.UserByOIDCIdentity(ctx, "https://issuer.example", "sub-1")
	if err != nil || got.ID != a.ID {
		t.Fatalf("bound subject resolves to %v (err %v), want A %s", got.ID, err, a.ID)
	}
	// Binding the same pair to B is refused, never a silent re-route.
	if _, err := s.BindOIDCIdentity(ctx, b.ID, "https://issuer.example", "sub-1", "b@example.com"); !errors.Is(err, store.ErrExists) {
		t.Fatalf("rebind to another user: err=%v want ErrExists", err)
	}
	got, _ = s.UserByOIDCIdentity(ctx, "https://issuer.example", "sub-1")
	if got.ID != a.ID {
		t.Fatalf("after refused rebind, subject resolves to %s want A", got.ID)
	}
	// Issuer separation: same subject at another issuer is a distinct pair.
	if _, err := s.BindOIDCIdentity(ctx, b.ID, "https://other.example", "sub-1", "b@example.com"); err != nil {
		t.Fatal(err)
	}
	got, err = s.UserByOIDCIdentity(ctx, "https://other.example", "sub-1")
	if err != nil || got.ID != b.ID {
		t.Fatalf("other-issuer subject resolves to %s (err %v), want B", got.ID, err)
	}
	if _, err := s.UserByOIDCIdentity(ctx, "https://issuer.example", "nobody"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown pair: err=%v want ErrNotFound", err)
	}
}
