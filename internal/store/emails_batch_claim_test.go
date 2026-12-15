package store_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// batchDirectProject seeds a project whose sending domain selects a
// direct provider row, so ClaimEmails("smtp", ...) applies the direct
// per-destination cap and fairness to its batches.
func batchDirectProject(t *testing.T, ctx context.Context, s *store.Store) string {
	t.Helper()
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
	return p.ID
}

func claimBatch(t *testing.T, ctx context.Context, s *store.Store, providerName string, limit int) []store.Email {
	t.Helper()
	batch, err := s.ClaimEmails(ctx, providerName, limit)
	if err != nil {
		t.Fatalf("ClaimEmails(limit=%d): %v", limit, err)
	}
	return batch
}

func batchIDs(batch []store.Email) []string {
	ids := make([]string, len(batch))
	for i, e := range batch {
		ids[i] = e.ID
	}
	return ids
}

// One batch must reproduce the sequential claim order exactly: the
// direct fairness interleaving across destination domains and the
// per-destination cap evaluated against the batch's own earlier picks
// (6 seeded to alpha.test, at most DirectPerDestinationConcurrency of
// them, interleaved one per domain at a time, then nothing claimable).
func TestClaimEmailsBatchDirectCapFairnessAndOrder(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	projectID := batchDirectProject(t, ctx, s)

	seq := 0
	alphas := seedDirectClaimEmails(t, ctx, pool, s, projectID, &seq, "alpha.test", 6)
	betas := seedDirectClaimEmails(t, ctx, pool, s, projectID, &seq, "beta.test", 2)
	gammas := seedDirectClaimEmails(t, ctx, pool, s, projectID, &seq, "gamma.test", 2)

	batch := claimBatch(t, ctx, s, "smtp", 8)
	want := []string{alphas[0].ID, betas[0].ID, gammas[0].ID, alphas[1].ID, betas[1].ID, gammas[1].ID, alphas[2].ID}
	got := batchIDs(batch)
	if len(got) != len(want) {
		t.Fatalf("batch claimed %d emails %v (domains %v), want %d in sequential order %v", len(got), got, destinationDomains(batch), len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("batch[%d] = %s, want sequential claim order %v (domains %v)", i, got[i], want, destinationDomains(batch))
		}
	}
	for _, e := range batch {
		if e.Status != "sending" || e.Attempts != 1 {
			t.Fatalf("claimed %+v, want first sending attempt", e)
		}
		if len(e.Recipients) != 1 {
			t.Fatalf("claimed %s has %d recipients, want the seeded recipient loaded", e.ID, len(e.Recipients))
		}
	}
	// The batch capped out: a follow-up batch finds nothing claimable
	// (the uncapped alpha.test remainder stays queued behind the cap).
	if next := claimBatch(t, ctx, s, "smtp", 8); len(next) != 0 {
		t.Fatalf("follow-up batch claimed %v, want nothing (alpha.test at cap)", batchIDs(next))
	}
	var sending, attempted int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM emails WHERE project_id = $1 AND status = 'sending'`, projectID).Scan(&sending); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE project_id = $1 AND type = 'email.attempted' AND subject_id = ANY($2)`, projectID, got).Scan(&attempted); err != nil {
		t.Fatal(err)
	}
	if sending != len(want) || attempted != len(want) {
		t.Fatalf("sending=%d attempted_events=%d, want %d each", sending, attempted, len(want))
	}
}

// A batch must count another claimer's committed in-flight sends toward
// the cap: after a first claimer holds 2 alpha.test sends, the next
// batch may take only one more alpha.test email, not a full cap's worth.
func TestClaimEmailsBatchCountsOtherClaimerInFlight(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	projectID := batchDirectProject(t, ctx, s)

	seq := 0
	alphas := seedDirectClaimEmails(t, ctx, pool, s, projectID, &seq, "alpha.test", 5)
	betas := seedDirectClaimEmails(t, ctx, pool, s, projectID, &seq, "beta.test", 2)

	// First claimer takes the fairness head: alpha, then beta.
	first := claimBatch(t, ctx, s, "smtp", 2)
	if got, want := batchIDs(first), []string{alphas[0].ID, betas[0].ID}; len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("first batch %v, want %v", got, want)
	}

	// Second claimer: beta finishes first (in-flight 1 < alpha 2 after
	// alpha's second pick), alpha stops at the cap counting the first
	// claimer's send: beta, alpha, alpha — alpha total 3, the cap.
	second := claimBatch(t, ctx, s, "smtp", 8)
	wantSecond := []string{alphas[1].ID, betas[1].ID, alphas[2].ID}
	if got := batchIDs(second); len(got) != len(wantSecond) {
		t.Fatalf("second batch %v (domains %v), want %v", got, destinationDomains(second), wantSecond)
	} else {
		for i := range wantSecond {
			if got[i] != wantSecond[i] {
				t.Fatalf("second batch %v, want %v (domains %v)", got, wantSecond, destinationDomains(second))
			}
		}
	}
	var alphaSending int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM emails e JOIN email_recipients r ON r.email_id = e.id
		WHERE e.project_id = $1 AND e.status = 'sending' AND r.address LIKE '%@alpha.test'`, projectID).Scan(&alphaSending); err != nil {
		t.Fatal(err)
	}
	if alphaSending != store.DirectPerDestinationConcurrency {
		t.Fatalf("alpha.test sending = %d across both claimers, want the cap %d", alphaSending, store.DirectPerDestinationConcurrency)
	}
}

// Concurrent batch claimers (the SKIP LOCKED contract) never take the
// same row: the union of four racing claimers over 60 due rows is
// exactly the seeded set, each row claimed once.
func TestClaimEmailsConcurrentClaimersDisjoint(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	seq := 0
	seeded := seedDirectClaimEmails(t, ctx, pool, s, p.ID, &seq, "alpha.test", 60)

	var mu sync.Mutex
	claimed := map[string]int{}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 1000 {
				batch, err := s.ClaimEmails(ctx, "smtp", 8)
				if err != nil {
					t.Errorf("ClaimEmails: %v", err)
					return
				}
				if len(batch) == 0 {
					return
				}
				mu.Lock()
				for _, e := range batch {
					claimed[e.ID]++
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if len(claimed) != len(seeded) {
		t.Fatalf("concurrent claimers claimed %d distinct emails, want all %d seeded", len(claimed), len(seeded))
	}
	for _, e := range seeded {
		if claimed[e.ID] != 1 {
			t.Fatalf("email %s claimed %d times across concurrent batches, want exactly 1", e.ID, claimed[e.ID])
		}
	}
}

// Two racing direct claimers: batches stay disjoint (SKIP LOCKED), and
// no single batch exceeds the per-destination cap counting its own
// picks and the committed in-flight sends it observed.
func TestClaimEmailsConcurrentDirectBatchesRespectCap(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	projectID := batchDirectProject(t, ctx, s)

	seq := 0
	seedDirectClaimEmails(t, ctx, pool, s, projectID, &seq, "alpha.test", 6)
	seedDirectClaimEmails(t, ctx, pool, s, projectID, &seq, "beta.test", 6)
	seedDirectClaimEmails(t, ctx, pool, s, projectID, &seq, "gamma.test", 6)

	var mu sync.Mutex
	var batches [][]store.Email
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 1000 {
				batch, err := s.ClaimEmails(ctx, "smtp", 8)
				if err != nil {
					t.Errorf("ClaimEmails: %v", err)
					return
				}
				if len(batch) == 0 {
					return
				}
				mu.Lock()
				batches = append(batches, batch)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	seen := map[string]bool{}
	for _, batch := range batches {
		counts := map[string]int{}
		for _, e := range batch {
			if seen[e.ID] {
				t.Fatalf("email %s claimed by two concurrent batches", e.ID)
			}
			seen[e.ID] = true
			counts[destinationDomains([]store.Email{e})[0]]++
		}
		for domain, n := range counts {
			if n > store.DirectPerDestinationConcurrency {
				t.Fatalf("batch claimed %d emails to %s, over the per-destination cap %d (batch domains %v)", n, domain, store.DirectPerDestinationConcurrency, destinationDomains(batch))
			}
		}
	}
	if len(seen) == 0 {
		t.Fatal("concurrent direct claimers claimed nothing")
	}
}

// Broadcast priority holds inside a batch, and a due scheduled row in
// the batch still writes email.queued before its email.attempted, as
// the single claim did.
func TestClaimEmailsBatchBroadcastPriorityAndScheduledEvents(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	text := "body"
	bc, _, err := s.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: p.ID, Sender: "news@example.com", Subject: "Campaign", Text: &text,
		To: []string{"one@example.com"}, Tags: map[string]string{"broadcast": "bc_test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	tx, _, err := s.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: p.ID, Sender: "sender@example.com", Subject: "Transactional", Text: &text,
		To: []string{"two@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	batch := claimBatch(t, ctx, s, "smtp", 2)
	if got := batchIDs(batch); len(got) != 2 || got[0] != tx.ID || got[1] != bc.ID {
		t.Fatalf("batch %v, want transactional %s ahead of broadcast %s", got, tx.ID, bc.ID)
	}

	// Scheduled row due now, claimed in a batch with a queued row: its
	// event trail keeps the queued-before-attempted order.
	future := time.Now().Add(time.Hour)
	sched, _, err := s.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: p.ID, Sender: "sender@example.com", Subject: "Scheduled", Text: &text,
		To: []string{"three@example.com"}, ScheduledAt: &future,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE emails SET scheduled_at = now() - interval '1 second' WHERE id = $1`, sched.ID); err != nil {
		t.Fatal(err)
	}
	batch = claimBatch(t, ctx, s, "smtp", 1)
	if len(batch) != 1 || batch[0].ID != sched.ID {
		t.Fatalf("scheduled batch %v, want [%s]", batchIDs(batch), sched.ID)
	}
	rows, err := pool.Query(ctx, `SELECT type FROM events WHERE subject_id = $1 AND project_id = $2 AND type IN ('email.queued','email.attempted') ORDER BY seq`, sched.ID, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var types []string
	for rows.Next() {
		var typ string
		if err := rows.Scan(&typ); err != nil {
			t.Fatal(err)
		}
		types = append(types, typ)
	}
	if len(types) != 2 || types[0] != "email.queued" || types[1] != "email.attempted" {
		t.Fatalf("scheduled batch events %v, want [email.queued email.attempted]", types)
	}
}

// The bounded fast path (no direct instance provider and no direct
// provider rows anywhere) must claim in exactly the order the
// materialized recursive claim did — FIFO within the transactional
// class, stale-sending lease reclaim, scheduled promotion — while
// carrying raw_mime with the picked rows. Adding a direct provider row
// (even one nothing selects) must flip the claim back to the recursive
// path with identical observable results, as must a "direct" instance
// provider name. The direct-cap/fairness batches above already cover the
// recursive path's cap behaviour; this pins the equivalence of the two
// paths at the claim boundary.
func TestClaimEmailsBoundedFastPathAndDirectFallbackIdentical(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	seq := 0
	seeded := seedDirectClaimEmails(t, ctx, pool, s, p.ID, &seq, "alpha.test", 6)
	if _, err := pool.Exec(ctx, `UPDATE emails SET raw_mime = 'raw-zero'::bytea WHERE id = $1`, seeded[0].ID); err != nil {
		t.Fatal(err)
	}

	// Fast path: bounded FIFO batches, raw_mime riding along.
	batch := claimBatch(t, ctx, s, "smtp", 3)
	if got, want := batchIDs(batch), []string{seeded[0].ID, seeded[1].ID, seeded[2].ID}; len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("fast-path batch %v, want FIFO %v", got, want)
	}
	if string(batch[0].RawMIME) != "raw-zero" {
		t.Fatalf("fast-path claimed raw_mime %q, want %q (carried on the picked row)", batch[0].RawMIME, "raw-zero")
	}
	batch = claimBatch(t, ctx, s, "smtp", 3)
	if got, want := batchIDs(batch), []string{seeded[3].ID, seeded[4].ID, seeded[5].ID}; len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("fast-path second batch %v, want FIFO %v", got, want)
	}

	// Lease reclaim: a stale sending row is claimable again and, holding
	// the earliest next_attempt_at, claims ahead of a due scheduled row.
	if _, err := pool.Exec(ctx, `UPDATE emails SET updated_at = now() - interval '3 minutes' WHERE id = $1`, seeded[1].ID); err != nil {
		t.Fatal(err)
	}
	text := "body"
	future := time.Now().Add(time.Hour)
	sched, _, err := s.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: p.ID, Sender: "sender@example.com", Subject: "Scheduled", Text: &text,
		To: []string{"three@example.com"}, ScheduledAt: &future,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE emails SET scheduled_at = now() - interval '1 second' WHERE id = $1`, sched.ID); err != nil {
		t.Fatal(err)
	}
	batch = claimBatch(t, ctx, s, "smtp", 1)
	if len(batch) != 1 || batch[0].ID != seeded[1].ID || batch[0].Attempts != 2 {
		t.Fatalf("lease-reclaim batch %v, want stale %s attempt 2", batchIDs(batch), seeded[1].ID)
	}
	batch = claimBatch(t, ctx, s, "smtp", 1)
	if len(batch) != 1 || batch[0].ID != sched.ID {
		t.Fatalf("scheduled batch %v, want [%s]", batchIDs(batch), sched.ID)
	}

	// Fallback: a direct provider row now exists (selected by nothing),
	// so claims take the recursive path — same FIFO order, same raw_mime
	// readback, attempted events still naming the instance provider.
	if _, err := s.CreateProvider(ctx, store.Provider{
		ProjectID: p.ID, Name: "direct", Type: "direct", CredentialsEncrypted: []byte("{}"),
	}); err != nil {
		t.Fatal(err)
	}
	more := seedDirectClaimEmails(t, ctx, pool, s, p.ID, &seq, "alpha.test", 4)
	if _, err := pool.Exec(ctx, `UPDATE emails SET raw_mime = 'raw-more'::bytea WHERE id = $1`, more[0].ID); err != nil {
		t.Fatal(err)
	}
	batch = claimBatch(t, ctx, s, "smtp", 2)
	if got, want := batchIDs(batch), []string{more[0].ID, more[1].ID}; len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("direct-exists fallback batch %v, want FIFO %v", got, want)
	}
	if string(batch[0].RawMIME) != "raw-more" {
		t.Fatalf("fallback claimed raw_mime %q, want %q", batch[0].RawMIME, "raw-more")
	}
	// A "direct" instance provider name also takes the recursive path:
	// with it every row's effective type is direct, so the remaining
	// alpha.test rows sit behind the per-destination cap (the earlier
	// claimed-and-still-sending alpha rows count in flight), while a
	// fresh destination claims FIFO under the cap.
	directSeeds := seedDirectClaimEmails(t, ctx, pool, s, p.ID, &seq, "delta.test", 2)
	batch = claimBatch(t, ctx, s, "direct", 2)
	if got, want := batchIDs(batch), []string{directSeeds[0].ID, directSeeds[1].ID}; len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("direct-instance fallback batch %v, want FIFO %v", got, want)
	}
}

// Fast-path picks are stamped FastPathClaim (the worker requeues
// such a pick untouched if its routing has become direct), and the
// moment a direct provider row exists the very next claim falls
// back — in the same ClaimEmails call — to the direct-aware
// materialized path: picks are unstamped and the per-destination
// cap binds against the still-sending fast-path picks, which now
// resolve to direct.
func TestClaimEmailsFastPathStampAndDirectFallbackAppliesCap(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	seq := 0
	alphas := seedDirectClaimEmails(t, ctx, pool, s, p.ID, &seq, "alpha.test", 6)
	seedDirectClaimEmails(t, ctx, pool, s, p.ID, &seq, "beta.test", 2)

	// No direct provider anywhere: the bounded fast path claims
	// FIFO and stamps every pick.
	batch := claimBatch(t, ctx, s, "smtp", 2)
	if got, want := batchIDs(batch), []string{alphas[0].ID, alphas[1].ID}; len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("fast-path batch %v, want FIFO %v", got, want)
	}
	for _, e := range batch {
		if !e.FastPathClaim {
			t.Fatalf("fast-path pick %s unstamped, want FastPathClaim=true", e.ID)
		}
	}

	// A direct provider row appears and the sending domain selects
	// it. The next claim must not return an empty batch (gated fast
	// path) nor an uncapped one (fast picks): in this same call it
	// falls back to the materialized path, where the two sending
	// alphas now count in flight, so exactly one more alpha fits
	// under the cap alongside both betas — all unstamped.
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
	batch = claimBatch(t, ctx, s, "smtp", 8)
	counts := map[string]int{}
	claimedAlpha := ""
	for _, e := range batch {
		if e.FastPathClaim {
			t.Fatalf("fallback pick %s stamped FastPathClaim, want materialized (false)", e.ID)
		}
		for _, d := range destinationDomains([]store.Email{e}) {
			counts[d]++
			if d == "alpha.test" {
				claimedAlpha = e.ID
			}
		}
	}
	if len(batch) != 3 || counts["alpha.test"] != 1 || counts["beta.test"] != 2 {
		t.Fatalf("fallback batch domains=%v counts=%v, want 1x alpha.test + 2x beta.test in the same call", destinationDomains(batch), counts)
	}
	if claimedAlpha != alphas[2].ID {
		t.Fatalf("fallback alpha pick = %s, want next FIFO alpha %s", claimedAlpha, alphas[2].ID)
	}
	// The cap now binds (3 alphas in flight): a further claim in
	// the same state returns nothing rather than uncapped alphas.
	if batch = claimBatch(t, ctx, s, "smtp", 8); len(batch) != 0 {
		t.Fatalf("capped claim returned %v, want nothing claimable", batchIDs(batch))
	}
}

// A domain whose failover provider_chain places a direct provider at
// position 2 (fallback behind SMTP) must still apply the direct
// per-destination cap in ClaimEmails, both for picks and for in-flight
// counting in sending_dest.
func TestClaimEmailsDirectCapAppliesWhenDirectIsFallbackInProviderChain(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	smtpType := "smtp"
	smtpHost := "127.0.0.1"
	smtpPort := 2525
	smtpSec := "none"
	smtpRow, err := s.CreateProvider(ctx, store.Provider{
		ProjectID: p.ID, Name: "smtp", Type: smtpType, Host: &smtpHost, Port: &smtpPort, Security: &smtpSec,
		CredentialsEncrypted: []byte("{}"),
	})
	if err != nil {
		t.Fatal(err)
	}
	directRow, err := s.CreateProvider(ctx, store.Provider{
		ProjectID: p.ID, Name: "direct", Type: "direct", CredentialsEncrypted: []byte("{}"),
	})
	if err != nil {
		t.Fatal(err)
	}
	dom, err := s.CreateDomain(ctx, p.ID, "example.com", &smtpType, &smtpRow.ID, nil, []byte("test-key"), nil)
	if err != nil {
		t.Fatal(err)
	}
	// Primary is SMTP, direct is fallback at index 2.
	if _, err := pool.Exec(ctx, `UPDATE domains SET provider_chain = $1 WHERE id = $2`, []string{smtpRow.ID, directRow.ID}, dom.ID); err != nil {
		t.Fatal(err)
	}

	seq := 0
	alphas := seedDirectClaimEmails(t, ctx, pool, s, p.ID, &seq, "alpha.test", 5)
	batch := claimBatch(t, ctx, s, "smtp", 5)
	if len(batch) != store.DirectPerDestinationConcurrency {
		t.Fatalf("claimed %d (%v), want capped %d for fallback direct chain", len(batch), batchIDs(batch), store.DirectPerDestinationConcurrency)
	}
	for i := 0; i < store.DirectPerDestinationConcurrency; i++ {
		if batch[i].ID != alphas[i].ID {
			t.Fatalf("pick %d = %s, want %s", i, batch[i].ID, alphas[i].ID)
		}
	}
	if next := claimBatch(t, ctx, s, "smtp", 5); len(next) != 0 {
		t.Fatalf("follow-up claim under saturated fallback chain returned %v, want nothing", batchIDs(next))
	}
}
