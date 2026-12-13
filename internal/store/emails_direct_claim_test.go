package store_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// seedDirectClaimEmails inserts n due emails to one destination domain each,
// staggered one second apart in insertion order so FIFO alone would claim
// them in seed order. Claimed rows are left in 'sending' by the caller, which
// is what makes them count as in flight for the per-destination cap.
func seedDirectClaimEmails(t *testing.T, ctx context.Context, pool *pgxpool.Pool, s *store.Store, projectID string, seq *int, domain string, n int) []store.Email {
	t.Helper()
	text := "body"
	var out []store.Email
	for range n {
		*seq++
		e, _, err := s.CreateEmail(ctx, store.CreateEmailInput{
			ProjectID: projectID, Sender: "sender@example.com", Subject: "seed", Text: &text,
			To: []string{"to@" + domain},
		})
		if err != nil {
			t.Fatalf("seed %s: %v", domain, err)
		}
		if _, err := pool.Exec(ctx, `
			UPDATE emails
			SET next_attempt_at = now() - interval '100 seconds' + $2::int * interval '1 second',
			    created_at      = now() - interval '100 seconds' + $2::int * interval '1 second'
			WHERE id = $1`, e.ID, *seq); err != nil {
			t.Fatalf("stagger %s: %v", e.ID, err)
		}
		out = append(out, e)
	}
	return out
}

func destinationDomains(claimed []store.Email) []string {
	var out []string
	for _, e := range claimed {
		if len(e.Recipients) == 0 {
			out = append(out, "")
			continue
		}
		at := strings.LastIndex(e.Recipients[0].Address, "@")
		out = append(out, strings.ToLower(e.Recipients[0].Address[at+1:]))
	}
	return out
}

// claimDirectBatch claims until the store reports nothing claimable and
// returns every claimed email in claim order.
func claimDirectBatch(t *testing.T, ctx context.Context, s *store.Store, providerName string, max int) []store.Email {
	t.Helper()
	var claimed []store.Email
	for range max {
		e, ok, err := s.ClaimEmail(ctx, providerName)
		if err != nil {
			t.Fatalf("ClaimEmail: %v", err)
		}
		if !ok {
			break
		}
		claimed = append(claimed, e)
	}
	return claimed
}

// A busy destination domain must neither exceed the in-flight cap nor keep
// the claim head-of-line: with direct selected on the sending domain, a
// batch over 6 busy-domain emails and 2+2 to other domains claims at most
// DirectPerDestinationConcurrency to the busy domain, interleaves the other
// domains immediately, and then stops (the remaining busy rows stay queued
// behind the cap). Without the cap and ordering this claims all 6 busy
// rows first.
func TestClaimEmailDirectPerDestinationCapAndFairness(t *testing.T) {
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
	seedDirectClaimEmails(t, ctx, pool, s, p.ID, &seq, "alpha.test", 6)
	seedDirectClaimEmails(t, ctx, pool, s, p.ID, &seq, "beta.test", 2)
	seedDirectClaimEmails(t, ctx, pool, s, p.ID, &seq, "gamma.test", 2)

	claimed := claimDirectBatch(t, ctx, s, "smtp", 12)
	domains := destinationDomains(claimed)
	counts := map[string]int{}
	for _, d := range domains {
		counts[d]++
	}
	if counts["alpha.test"] > store.DirectPerDestinationConcurrency {
		t.Fatalf("claimed %d emails to alpha.test, cap is %d (claims: %v)", counts["alpha.test"], store.DirectPerDestinationConcurrency, domains)
	}
	if len(claimed) != 7 || counts["alpha.test"] != 3 || counts["beta.test"] != 2 || counts["gamma.test"] != 2 {
		t.Fatalf("claimed %v (counts %v), want 3x alpha.test + 2x beta.test + 2x gamma.test then nothing claimable", domains, counts)
	}
	// Fairness ordering: the first three claims already cover three domains.
	firstThree := map[string]bool{}
	for _, d := range domains[:3] {
		firstThree[d] = true
	}
	if len(firstThree) != 3 {
		t.Fatalf("first three claims %v, want one per destination domain", domains[:3])
	}
	// The capped busy rows remain queued, not lost.
	var queuedAlpha int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM emails e JOIN email_recipients r ON r.email_id = e.id
		WHERE e.project_id = $1 AND e.status = 'queued' AND r.address LIKE '%@alpha.test'`, p.ID).Scan(&queuedAlpha); err != nil {
		t.Fatal(err)
	}
	if queuedAlpha != 3 {
		t.Fatalf("queued alpha.test emails = %d, want the 3 uncapped remainder queued", queuedAlpha)
	}
}

// The instance provider fallback is direct too: with no provider row or
// domain selection, ClaimEmail("direct") applies the same cap and fairness.
func TestClaimEmailDirectInstanceProviderCap(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}

	seq := 0
	seedDirectClaimEmails(t, ctx, pool, s, p.ID, &seq, "alpha.test", 5)
	seedDirectClaimEmails(t, ctx, pool, s, p.ID, &seq, "beta.test", 2)

	claimed := claimDirectBatch(t, ctx, s, "direct", 10)
	domains := destinationDomains(claimed)
	counts := map[string]int{}
	for _, d := range domains {
		counts[d]++
	}
	if len(claimed) != 5 || counts["alpha.test"] != store.DirectPerDestinationConcurrency || counts["beta.test"] != 2 {
		t.Fatalf("claimed %v (counts %v), want %dx alpha.test + 2x beta.test then nothing claimable", domains, counts, store.DirectPerDestinationConcurrency)
	}
	if len(domains) < 2 || domains[0] == domains[1] {
		t.Fatalf("first two claims %v, want different destination domains", domains)
	}
}

// Non-direct providers are untouched by the direct rules: no cap, plain
// FIFO claim order to a single destination domain.
func TestClaimEmailNonDirectUnchangedByDirectCap(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}

	seq := 0
	seeded := seedDirectClaimEmails(t, ctx, pool, s, p.ID, &seq, "alpha.test", 5)

	claimed := claimDirectBatch(t, ctx, s, "smtp", 5)
	if len(claimed) != 5 {
		t.Fatalf("claimed %d smtp emails, want all 5 (no direct cap)", len(claimed))
	}
	for i, e := range claimed {
		if e.ID != seeded[i].ID {
			t.Fatalf("claim %d = %s, want FIFO %s", i, e.ID, seeded[i].ID)
		}
	}
}
