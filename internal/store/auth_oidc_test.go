package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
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
	// One user cannot bind two subjects on the same issuer
	// (UNIQUE (user_id, issuer)).
	if _, err := s.BindOIDCIdentity(ctx, a.ID, "https://issuer.example", "sub-2", "a@example.com"); !errors.Is(err, store.ErrExists) {
		t.Fatalf("second subject same user+issuer: err=%v want ErrExists", err)
	}
	if _, err := s.UserByOIDCIdentity(ctx, "https://issuer.example", "sub-2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second subject bound despite refusal: err=%v want ErrNotFound", err)
	}
}

func TestSyncMembershipRoleGuards(t *testing.T) {
	ctx := context.Background()
	s := store.New(testdb.New(t))
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	owner, err := s.CreateOIDCUser(ctx, "Owner", "owner@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddMembership(ctx, p.ID, owner.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	// Sole owner is never demoted by a sync.
	if err := s.SyncMembershipRole(ctx, p.ID, owner.ID, "developer"); !errors.Is(err, store.ErrLastOwner) {
		t.Fatalf("sync sole owner: err=%v want ErrLastOwner", err)
	}
	if role, err := s.MembershipRole(ctx, p.ID, owner.ID); err != nil || role != "owner" {
		t.Fatalf("sole owner role: %q err=%v", role, err)
	}
	// Sync to the current role is a no-op success.
	if err := s.SyncMembershipRole(ctx, p.ID, owner.ID, "owner"); err != nil {
		t.Fatalf("sync same role: %v", err)
	}
	// A second owner lifts the guard; the sync lands.
	second, err := s.CreateOIDCUser(ctx, "Second", "second@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddMembership(ctx, p.ID, second.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncMembershipRole(ctx, p.ID, owner.ID, "developer"); err != nil {
		t.Fatalf("sync owner with second owner: %v", err)
	}
	if role, err := s.MembershipRole(ctx, p.ID, owner.ID); err != nil || role != "developer" {
		t.Fatalf("synced role: %q err=%v want developer", role, err)
	}
	// A non-owner member syncs freely.
	if err := s.SyncMembershipRole(ctx, p.ID, owner.ID, "viewer"); err != nil {
		t.Fatalf("sync non-owner: %v", err)
	}
	// Removed memberships are ErrNotFound and never resurrected.
	if err := s.RemoveMember(ctx, p.ID, owner.ID, "owner@example.com", store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncMembershipRole(ctx, p.ID, owner.ID, "admin"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("sync removed membership: err=%v want ErrNotFound", err)
	}
	if _, err := s.MembershipRole(ctx, p.ID, owner.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("membership resurrected: err=%v want ErrNotFound", err)
	}
}
