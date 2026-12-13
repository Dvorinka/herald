package store_test

import (
	"context"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// ClaimEmails claims up to n due rows in one transaction, in FIFO order,
// leaving each in 'sending' with attempts incremented and an
// email.attempted event — the same per-row effects sequential ClaimEmail
// calls produce.
func TestClaimEmailsBatchOrderAndEvents(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	seq := 0
	seeded := seedDirectClaimEmails(t, ctx, pool, s, p.ID, &seq, "alpha.test", 5)

	batch, err := s.ClaimEmails(ctx, "smtp", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(batch) != 2 || batch[0].ID != seeded[0].ID || batch[1].ID != seeded[1].ID {
		t.Fatalf("first batch = %v, want first two seeded emails in order", batch)
	}
	for _, e := range batch {
		if e.Attempts != 1 || e.Status != "sending" || len(e.Recipients) != 1 {
			t.Fatalf("claimed %+v: want sending, attempts 1, recipients loaded", e)
		}
	}
	rest, err := s.ClaimEmails(ctx, "smtp", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rest) != 3 {
		t.Fatalf("second batch claimed %d, want the remaining 3", len(rest))
	}
	empty, err := s.ClaimEmails(ctx, "smtp", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(empty) != 0 {
		t.Fatalf("third batch claimed %d, want 0 (nothing due)", len(empty))
	}
	var attempted int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE project_id = $1 AND type = 'email.attempted'`, p.ID).Scan(&attempted); err != nil {
		t.Fatal(err)
	}
	if attempted != 5 {
		t.Fatalf("email.attempted events = %d, want 5 (one per claimed email)", attempted)
	}
}

// The direct per-destination cap holds within a single batch claim: rows
// marked sending earlier in the same transaction count as in flight, so
// one ClaimEmails call cannot overshoot DirectPerDestinationConcurrency
// to one destination domain.
func TestClaimEmailsBatchDirectCapWithinBatch(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	directType := "direct"
	row, err := s.CreateProvider(ctx, store.Provider{
		ProjectID: p.ID, Name: "direct", Type: "direct", CredentialsEncrypted: []byte("{}"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDomain(ctx, p.ID, "example.com", &directType, &row.ID, nil, []byte("test-key"), nil); err != nil {
		t.Fatal(err)
	}
	seq := 0
	seedDirectClaimEmails(t, ctx, pool, s, p.ID, &seq, "alpha.test", 5)
	seedDirectClaimEmails(t, ctx, pool, s, p.ID, &seq, "beta.test", 2)

	batch, err := s.ClaimEmails(ctx, "smtp", 10)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, d := range destinationDomains(batch) {
		counts[d]++
	}
	if counts["alpha.test"] != store.DirectPerDestinationConcurrency || counts["beta.test"] != 2 {
		t.Fatalf("batch destination counts = %v, want %dx alpha.test + 2x beta.test", counts, store.DirectPerDestinationConcurrency)
	}
	var queuedAlpha int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM emails e JOIN email_recipients r ON r.email_id = e.id
		WHERE e.project_id = $1 AND e.status = 'queued' AND r.address LIKE '%@alpha.test'`, p.ID).Scan(&queuedAlpha); err != nil {
		t.Fatal(err)
	}
	if queuedAlpha != 5-store.DirectPerDestinationConcurrency {
		t.Fatalf("queued alpha.test emails = %d, want the over-cap remainder queued", queuedAlpha)
	}
}
