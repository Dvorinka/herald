package store_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/id"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func insertStoreUser(t *testing.T, pool *pgxpool.Pool, name, email string) string {
	t.Helper()
	uid := id.New("usr")
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO users (id, name, email, password_hash) VALUES ($1, $2, $3, 'x')`, uid, name, email); err != nil {
		t.Fatal(err)
	}
	return uid
}

func TestProjectsForUserReturnsRateLimitOverrides(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)

	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	other, _, _, err := s.CreateProject(ctx, "beta", "Beta", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	uid := insertStoreUser(t, pool, "Owner", "owner@example.com")
	if err := s.AddMembership(ctx, p.ID, uid, "owner"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMembership(ctx, other.ID, uid, "viewer"); err != nil {
		t.Fatal(err)
	}
	seven, zero := 7, 0
	if _, err := s.SetProjectRateLimits(ctx, "acme", &seven, &zero, store.EventActor{}); err != nil {
		t.Fatal(err)
	}

	projects, err := s.ProjectsForUser(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	bySlug := map[string]store.Membership{}
	for _, m := range projects {
		bySlug[m.ProjectSlug] = m
	}
	m, ok := bySlug["acme"]
	if !ok {
		t.Fatalf("projects for user missing acme: %+v", projects)
	}
	if m.RateLimitKeyPerMinute == nil || *m.RateLimitKeyPerMinute != 7 ||
		m.RateLimitProjectPerMinute == nil || *m.RateLimitProjectPerMinute != 0 {
		t.Fatalf("acme overrides key=%v project=%v, want 7/0", m.RateLimitKeyPerMinute, m.RateLimitProjectPerMinute)
	}
	m, ok = bySlug["beta"]
	if !ok {
		t.Fatalf("projects for user missing beta: %+v", projects)
	}
	if m.RateLimitKeyPerMinute != nil || m.RateLimitProjectPerMinute != nil {
		t.Fatalf("beta overrides key=%v project=%v, want nil/nil", m.RateLimitKeyPerMinute, m.RateLimitProjectPerMinute)
	}
}

func TestInviteLifecycleStore(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)

	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	ownerID := insertStoreUser(t, pool, "Owner", "owner@example.com")
	if err := s.AddMembership(ctx, p.ID, ownerID, "owner"); err != nil {
		t.Fatal(err)
	}

	hash := sha256.Sum256([]byte("invite-token"))
	inv, err := s.CreateInvite(ctx, p.ID, "dev@example.com", "developer", ownerID, hash[:], time.Now().Add(time.Hour), store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateInvite(ctx, p.ID, "dev@example.com", "viewer", ownerID, hash[:], time.Now().Add(time.Hour), store.EventActor{}); !errors.Is(err, store.ErrExists) {
		t.Fatalf("second pending invite err=%v, want ErrExists", err)
	}
	found, err := s.InviteByTokenHash(ctx, hash[:])
	if err != nil || found.ID != inv.ID {
		t.Fatalf("invite by token: %+v err=%v", found, err)
	}
	u, err := s.AcceptInvite(ctx, inv.ID, "", &store.User{Name: "Dev", Email: "dev@example.com", PasswordHash: "x"}, "")
	if err != nil {
		t.Fatalf("accept invite: %v", err)
	}
	if role, err := s.MembershipRole(ctx, p.ID, u.ID); err != nil || role != "developer" {
		t.Fatalf("membership after accept: role=%q err=%v", role, err)
	}
	if _, err := s.AcceptInvite(ctx, inv.ID, u.ID, nil, ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second accept err=%v, want ErrNotFound", err)
	}
	pending, err := s.ListPendingInvites(ctx, p.ID)
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending after accept: %d err=%v", len(pending), err)
	}
}

func TestLastOwnerGuardStore(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)

	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	ownerID := insertStoreUser(t, pool, "Owner", "owner@example.com")
	if err := s.AddMembership(ctx, p.ID, ownerID, "owner"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMemberRole(ctx, p.ID, ownerID, "owner@example.com", "admin", store.EventActor{}); !errors.Is(err, store.ErrLastOwner) {
		t.Fatalf("demote only owner err=%v, want ErrLastOwner", err)
	}
	if err := s.RemoveMember(ctx, p.ID, ownerID, "owner@example.com", store.EventActor{}); !errors.Is(err, store.ErrLastOwner) {
		t.Fatalf("remove only owner err=%v, want ErrLastOwner", err)
	}
	// A second owner lifts the guard for both operations.
	secondID := insertStoreUser(t, pool, "Second", "second@example.com")
	if err := s.AddMembership(ctx, p.ID, secondID, "owner"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMemberRole(ctx, p.ID, ownerID, "owner@example.com", "admin", store.EventActor{}); err != nil {
		t.Fatalf("demote owner with second owner: %v", err)
	}
	if err := s.RemoveMember(ctx, p.ID, ownerID, "owner@example.com", store.EventActor{}); err != nil {
		t.Fatalf("remove demoted owner: %v", err)
	}
	if err := s.RemoveMember(ctx, p.ID, secondID, "second@example.com", store.EventActor{}); !errors.Is(err, store.ErrLastOwner) {
		t.Fatalf("remove last remaining owner err=%v, want ErrLastOwner", err)
	}
}
