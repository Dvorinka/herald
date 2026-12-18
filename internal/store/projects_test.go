package store_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestEnsurePersonalProject(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)

	u, err := s.CreateOIDCUser(ctx, "Příliš Žluťoučký", "sam@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.EnsurePersonalProject(ctx, u, store.EventActor{UserID: u.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Role != "owner" || got[0].ProjectSlug != "prilis-zlutoucky" || got[0].ProjectName != "Příliš Žluťoučký's project" {
		t.Fatalf("personal project: %+v", got)
	}
	var keys int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM api_keys WHERE project_id = $1`, got[0].ProjectID).Scan(&keys); err != nil {
		t.Fatal(err)
	}
	if keys != 0 {
		t.Fatalf("personal project api keys=%d, want none", keys)
	}

	again, err := s.EnsurePersonalProject(ctx, u, store.EventActor{UserID: u.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 1 || again[0].ProjectID != got[0].ProjectID {
		t.Fatalf("repeat personal project: first %+v again %+v", got, again)
	}

	// The same display name in another account takes the next readable slug,
	// not a random one, while the first slug is occupied.
	other, err := s.CreateOIDCUser(ctx, "Příliš Žluťoučký", "other@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	otherGot, err := s.EnsurePersonalProject(ctx, other, store.EventActor{UserID: other.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(otherGot) != 1 || otherGot[0].ProjectSlug != "prilis-zlutoucky-2" {
		t.Fatalf("collision personal project: %+v", otherGot)
	}
}

func TestEnsurePersonalProjectConcurrent(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	u, err := s.CreateOIDCUser(ctx, "Sam Ortiz", "sam@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}

	const callers = 8
	ids := make(chan string, callers)
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := s.EnsurePersonalProject(ctx, u, store.EventActor{UserID: u.ID})
			if err != nil {
				errs <- err
				return
			}
			if len(got) != 1 {
				errs <- fmt.Errorf("memberships=%d, want 1", len(got))
				return
			}
			ids <- got[0].ProjectID
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	first := ""
	for projectID := range ids {
		if first == "" {
			first = projectID
		}
		if projectID != first {
			t.Fatalf("concurrent provisioning made two projects: %s and %s", first, projectID)
		}
	}
	var projects, memberships int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM projects`).Scan(&projects); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM project_memberships WHERE user_id = $1`, u.ID).Scan(&memberships); err != nil {
		t.Fatal(err)
	}
	if projects != 1 || memberships != 1 {
		t.Fatalf("concurrent provisioning rows: projects=%d memberships=%d, want 1 and 1", projects, memberships)
	}
}
