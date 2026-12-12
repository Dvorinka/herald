package store_test

import (
	"context"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestMarkDomainCheckedEmitsVerifiedOncePerTransition(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	publicKey := "public-key"
	d, err := s.CreateDomain(ctx, p.ID, "example.com", nil, nil, nil, []byte("sealed"), &publicKey)
	if err != nil {
		t.Fatal(err)
	}

	checkConcurrently := func(status string) {
		t.Helper()
		errs := make(chan error, 2)
		for range 2 {
			go func() { errs <- s.MarkDomainChecked(ctx, d.ID, status) }()
		}
		for range 2 {
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
		}
	}
	checkConcurrently("failing")

	var failedEvents, verifiedEvents, projectScoped int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE type = 'domain.failed' AND subject_id = $1`, d.ID).Scan(&failedEvents); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE type = 'domain.failed' AND subject_id = $1 AND project_id = $2`, d.ID, p.ID).Scan(&projectScoped); err != nil {
		t.Fatal(err)
	}
	if failedEvents != 1 || projectScoped != 1 {
		t.Fatalf("concurrent failed checks events=%d project-scoped=%d, want exactly 1/1", failedEvents, projectScoped)
	}
	checkConcurrently("verified")
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE type = 'domain.verified' AND subject_id = $1`, d.ID).Scan(&verifiedEvents); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE type = 'domain.verified' AND subject_id = $1 AND project_id = $2`, d.ID, p.ID).Scan(&projectScoped); err != nil {
		t.Fatal(err)
	}
	if verifiedEvents != 1 || projectScoped != 1 {
		t.Fatalf("concurrent verification events=%d project-scoped=%d, want exactly 1/1", verifiedEvents, projectScoped)
	}

	checkConcurrently("failing")
	checkConcurrently("verified")
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE type = 'domain.verified' AND subject_id = $1`, d.ID).Scan(&verifiedEvents); err != nil {
		t.Fatal(err)
	}
	if verifiedEvents != 2 {
		t.Fatalf("verified events after failing and reverifying=%d, want 2", verifiedEvents)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE type = 'domain.failed' AND subject_id = $1`, d.ID).Scan(&failedEvents); err != nil {
		t.Fatal(err)
	}
	if failedEvents != 2 {
		t.Fatalf("failed events after losing verification=%d, want 2", failedEvents)
	}
}
