package outbox

import (
	"context"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// countingDirectProvider records handoffs so the requeue test can
// prove the direct provider was never called for a fast-path claim.
type countingDirectProvider struct {
	sends atomic.Int32
}

func (p *countingDirectProvider) Name() string { return "direct" }

func (p *countingDirectProvider) Send(context.Context, provider.Message) (string, error) {
	p.sends.Add(1)
	return "direct:fake", nil
}

// The race the FastPathClaim guard exists for: an email is claimed
// by the bounded fast path (no direct provider existed then), and
// by handoff time its domain resolves to a direct provider that
// appeared after the claim. The worker must not hand off uncapped:
// it requeues the email untouched (no provider call, no consumed
// attempt, no failure), and the next — now direct-aware — claim
// delivers it through direct with the caps applied at claim time.
func TestFastPathClaimResolvingToDirectIsRequeuedWithoutCallingProvider(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	p, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	key := secret.Key{}
	text := "race me"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: p.ID, Sender: "sender@example.com", Subject: "Direct race", Text: &text, To: []string{"to@example.net"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Claim first, while no direct provider exists anywhere: this
	// is the fast-path pick the race produces.
	claimed, err := st.ClaimEmails(ctx, "none", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 || claimed[0].ID != e.ID {
		t.Fatalf("claimed %+v, want the seeded email", claimed)
	}
	if !claimed[0].FastPathClaim || claimed[0].Attempts != 1 {
		t.Fatalf("claimed fastPath=%v attempts=%d, want true/1", claimed[0].FastPathClaim, claimed[0].Attempts)
	}

	// Only now does routing become direct.
	plain, err := store.ProviderCredentials{}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sealedCreds, err := secret.Seal(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	row, err := st.CreateProvider(ctx, store.Provider{
		ProjectID: p.ID, Name: "direct", Type: "direct", CredentialsEncrypted: sealedCreds,
	})
	if err != nil {
		t.Fatal(err)
	}
	directType := "direct"
	sealedDKIM, publicKey := sealedTestDKIM(t, key)
	if _, err := st.CreateDomain(ctx, p.ID, "example.com", &directType, &row.ID, nil, sealedDKIM, &publicKey); err != nil {
		t.Fatal(err)
	}
	fetched, err := st.GetProvider(ctx, p.ID, row.ID)
	if err != nil {
		t.Fatal(err)
	}

	w := NewWorker(st, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), key, "", "", WithDeliveryConcurrency(1))
	defer w.Close()
	fake := &countingDirectProvider{}
	if _, err := w.providerCache.getOrBuild(providerCacheKeyFor(fetched), func() (provider.Provider, error) {
		return fake, nil
	}); err != nil {
		t.Fatal(err)
	}

	// Handoff decision for the fast-path claim: requeue, no call.
	oc, err := w.send(ctx, claimed[0])
	if err != nil {
		t.Fatal(err)
	}
	if !oc.RequeueForDirect || oc.HasTerminal || oc.EmailID != e.ID {
		t.Fatalf("outcome = %+v, want RequeueForDirect for %s with no terminal transition", oc, e.ID)
	}
	if got := fake.sends.Load(); got != 0 {
		t.Fatalf("direct provider called %d times for a requeued fast-path claim, want 0", got)
	}

	if err := st.CommitSendOutcomes(ctx, []store.SendOutcome{oc}); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetEmail(ctx, p.ID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "queued" || got.Attempts != 0 || got.LastError != nil {
		t.Fatalf("after requeue status=%s attempts=%d last_error=%v, want queued/0/nil (claim attempt unconsumed)", got.Status, got.Attempts, got.LastError)
	}
	for typ, want := range map[string]int{"email.failed": 0, "email.sent": 0, "email.suppression_checked": 0} {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = $2`, e.ID, typ).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != want {
			t.Fatalf("events %s=%d after requeue, want %d", typ, n, want)
		}
	}

	// The next claim is direct-aware (unstamped) and this time the
	// direct handoff happens — exactly once.
	reclaimed, err := st.ClaimEmails(ctx, "none", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(reclaimed) != 1 || reclaimed[0].ID != e.ID || reclaimed[0].FastPathClaim || reclaimed[0].Attempts != 1 {
		t.Fatalf("direct-aware reclaim = %+v, want %s unstamped at attempt 1", reclaimed, e.ID)
	}
	oc2, err := w.send(ctx, reclaimed[0])
	if err != nil {
		t.Fatal(err)
	}
	if oc2.RequeueForDirect || !oc2.HasTerminal || oc2.Status != "sent" {
		t.Fatalf("second outcome = %+v, want a sent terminal outcome via direct", oc2)
	}
	if got := fake.sends.Load(); got != 1 {
		t.Fatalf("direct provider called %d times after direct-aware claim, want 1", got)
	}
}
