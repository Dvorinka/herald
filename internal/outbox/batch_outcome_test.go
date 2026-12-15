package outbox

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// mixedOutcomeProvider decides per recipient: transient@ fails
// transiently, bad@ is permanently rejected naming the recipient, every
// other recipient is accepted.
type mixedOutcomeProvider struct {
	mu    sync.Mutex
	calls map[string]int
}

func (p *mixedOutcomeProvider) Name() string { return "fake" }

func (p *mixedOutcomeProvider) Send(_ context.Context, msg provider.Message) (string, error) {
	p.mu.Lock()
	p.calls[msg.ID]++
	p.mu.Unlock()
	for _, rcpt := range msg.To {
		switch {
		case strings.HasPrefix(rcpt, "transient@"):
			return "", &provider.Error{Transient: true, Err: errors.New("smtp 451 try again later")}
		case strings.HasPrefix(rcpt, "bad@"):
			return "", &provider.Error{Transient: false, Err: errors.New("smtp 550 5.1.1 user unknown"), Recipient: rcpt}
		}
	}
	return "fake:" + msg.ID, nil
}

func (p *mixedOutcomeProvider) callCount(id string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[id]
}

// Worker.send stamps the claimed generation onto every outcome it
// decides, so a stale worker whose lease was reclaimed cannot overwrite
// the newer claim's row (see store.SendOutcome.ExpectedAttempts and
// TestClaimReclaimStaleWorkerOutcomeFenced). ClaimEmails must report
// the incremented attempts for the stamp to fence anything.
func TestWorkerSendStampsExpectedAttempts(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := batchProject(t, ctx, st)
	text := "stamp body"
	if _, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "stamp",
		Text: &text, To: []string{"good@example.net"},
	}); err != nil {
		t.Fatal(err)
	}
	claimed, err := st.ClaimEmails(ctx, "fake", 1)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim: %v (n=%d)", err, len(claimed))
	}
	if claimed[0].Attempts != 1 {
		t.Fatalf("claimed attempts=%d, want 1", claimed[0].Attempts)
	}
	w := NewWorker(st, &mixedOutcomeProvider{calls: map[string]int{}}, slog.New(slog.NewTextHandler(io.Discard, nil)), secret.Key{}, "", "")
	oc, err := w.send(ctx, claimed[0])
	if err != nil {
		t.Fatal(err)
	}
	if !oc.HasTerminal || oc.Status != "sent" {
		t.Fatalf("outcome = %+v, want terminal sent", oc)
	}
	if oc.ExpectedAttempts != claimed[0].Attempts {
		t.Fatalf("outcome ExpectedAttempts=%d, want the claimed generation %d", oc.ExpectedAttempts, claimed[0].Attempts)
	}
	// The stamped outcome commits against its own claim generation.
	if err := st.CommitSendOutcomes(ctx, []store.SendOutcome{oc}); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetEmail(ctx, projectID, claimed[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sent" {
		t.Fatalf("email status=%s after stamped commit, want sent", got.Status)
	}
}

// One pool batch with every outcome kind: the outcomes commit together
// and each email lands exactly where the old per-send commit chain put
// it — sent, retry-queued, provider-failed with its bounce suppression,
// or suppressed before any handoff.
func TestWorkerBatchMixedOutcomesCommitTogether(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := batchProject(t, ctx, st)

	blockedAddr := "blocked@example.net"
	if _, err := st.CreateSuppression(ctx, projectID, "manual", &blockedAddr, nil, "operator block", nil); err != nil {
		t.Fatal(err)
	}
	text := "mixed batch body"
	seed := func(to string) string {
		e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
			ProjectID: projectID, Sender: "sender@example.com", Subject: "mixed " + to,
			Text: &text, To: []string{to},
		})
		if err != nil {
			t.Fatal(err)
		}
		return e.ID
	}
	var goodIDs []string
	for i := 0; i < 5; i++ {
		goodIDs = append(goodIDs, seed("good"+string(rune('0'+i))+"@example.net"))
	}
	transientID := seed("transient@example.net")
	badID := seed("bad@example.net")
	blockedID := seed(blockedAddr)

	fake := &mixedOutcomeProvider{calls: map[string]int{}}
	w := NewWorker(st, fake, slog.New(slog.NewTextHandler(io.Discard, nil)), secret.Key{}, "", "", WithDeliveryConcurrency(8))
	drainWorker(t, ctx, w)

	get := func(id string) store.Email {
		e, err := st.GetEmail(ctx, projectID, id)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	for _, id := range goodIDs {
		if got := get(id); got.Status != "sent" {
			t.Fatalf("good email %s status=%s, want sent", id, got.Status)
		}
		if got := fake.callCount(id); got != 1 {
			t.Fatalf("good email %s handoffs=%d, want 1", id, got)
		}
	}
	if got := get(transientID); got.Status != "queued" || !got.NextAttemptAt.After(time.Now()) {
		t.Fatalf("transient email status=%s next_attempt_at=%v, want queued with a future retry", got.Status, got.NextAttemptAt)
	}
	if got := get(badID); got.Status != "failed" {
		t.Fatalf("bad email status=%s, want failed", got.Status)
	}
	var bounceSuppressions int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM suppressions WHERE project_id = $1 AND type = 'bounce' AND lower(address) = 'bad@example.net'`, projectID).Scan(&bounceSuppressions); err != nil {
		t.Fatal(err)
	}
	if bounceSuppressions != 1 {
		t.Fatalf("bounce suppressions=%d, want 1 (written with the batch outcome)", bounceSuppressions)
	}
	if got := get(blockedID); got.Status != "suppressed" {
		t.Fatalf("blocked email status=%s, want suppressed", got.Status)
	}
	if got := fake.callCount(blockedID); got != 0 {
		t.Fatalf("blocked email handoffs=%d, want 0 (suppression precedes handoff)", got)
	}
	var suppressedEvents int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.suppressed' AND data->>'recipient' = $2`, blockedID, blockedAddr).Scan(&suppressedEvents); err != nil {
		t.Fatal(err)
	}
	if suppressedEvents != 1 {
		t.Fatalf("recipient suppressed events=%d, want 1", suppressedEvents)
	}
	for _, id := range goodIDs {
		var sent, checked int
		if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE type = 'email.sent'), count(*) FILTER (WHERE type = 'email.suppression_checked') FROM events WHERE subject_id = $1`, id).Scan(&sent, &checked); err != nil {
			t.Fatal(err)
		}
		if sent != 1 || checked != 1 {
			t.Fatalf("email %s sent events=%d suppression_checked=%d, want 1/1", id, sent, checked)
		}
	}
}

// Failover and cooldown under batched outcomes: a batch whose primary
// transiently fails every handoff delivers via the secondary, records
// one failover event per email, and mirrors both providers' health in
// the batch commit (the in-memory tracker still drives skip decisions
// inside the batch).
func TestWorkerBatchFailoverAndHealthUnderBatchCommit(t *testing.T) {
	primary := startSMTPSinkWithDataResponse(t, "451 4.3.0 temporary failure")
	secondary := startSMTPSink(t)
	pool, st, w, projectID, primaryRow, secondaryRow := failoverSetup(t, primary, secondary)
	ctx := context.Background()

	// The secondary's raw channel is tiny; drain it concurrently so its
	// handler goroutines never block a handoff.
	var secondaryRaw atomic.Int64
	go func() {
		for range secondary.raw {
			secondaryRaw.Add(1)
		}
	}()

	const n = 6
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		ids = append(ids, queueFailoverEmail(t, st, projectID, "batch failover"))
	}
	drainWorker(t, ctx, w)

	deadline := time.Now().Add(5 * time.Second)
	for secondaryRaw.Load() < n && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := secondaryRaw.Load(); got != n {
		t.Fatalf("secondary accepted %d messages, want %d", got, n)
	}
	for _, id := range ids {
		got, err := st.GetEmail(ctx, projectID, id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "sent" {
			t.Fatalf("email %s status=%s, want sent via secondary", id, got.Status)
		}
		var failovers int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.failover'`, id).Scan(&failovers); err != nil {
			t.Fatal(err)
		}
		if failovers != 1 {
			t.Fatalf("email %s failover events=%d, want exactly 1", id, failovers)
		}
	}
	var primaryHealth, secondaryHealth int
	var secondaryLastSuccess *time.Time
	if err := pool.QueryRow(ctx, `SELECT consecutive_failures FROM providers WHERE id = $1`, primaryRow.ID).Scan(&primaryHealth); err != nil {
		t.Fatal(err)
	}
	if primaryHealth < 1 {
		t.Fatalf("primary consecutive_failures=%d, want >=1 mirrored from the batch", primaryHealth)
	}
	if err := pool.QueryRow(ctx, `SELECT consecutive_failures, last_success_at FROM providers WHERE id = $1`, secondaryRow.ID).Scan(&secondaryHealth, &secondaryLastSuccess); err != nil {
		t.Fatal(err)
	}
	if secondaryHealth != 0 || secondaryLastSuccess == nil {
		t.Fatalf("secondary health failures=%d last_success_at=%v, want 0/set", secondaryHealth, secondaryLastSuccess)
	}
	var checks int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE project_id = $1 AND type = 'email.suppression_checked'`, projectID).Scan(&checks); err != nil {
		t.Fatal(err)
	}
	if checks < n || checks > 2*n {
		t.Fatalf("suppression_checked events=%d, want between %d and %d (one per handoff)", checks, n, 2*n)
	}
}

// A cancelled batch commits nothing: no suppression_checked events land
// for handoffs that never completed, the rows stay reclaimable, and the
// reclaiming delivery writes exactly one suppression_checked per email.
func TestWorkerBatchCancelCommitsNoOutcomeEvents(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := batchProject(t, ctx, st)
	ids := seedBatchEmails(t, ctx, st, projectID, 4, func(i int) string {
		return "cancelbatch" + string(rune('0'+i)) + "@example.net"
	})
	fake := &batchFakeProvider{release: make(chan struct{}), sent: map[string]int{}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	w := NewWorker(st, fake, log, secret.Key{}, "", "", WithDeliveryConcurrency(4))

	batchCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		_, err := w.ProcessOnce(batchCtx)
		done <- err
	}()
	waitForEntered(t, fake, 4)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled batch err=%v, want context.Canceled", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("cancelled batch did not return")
	}
	var checked, sent int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE type = 'email.suppression_checked'), count(*) FILTER (WHERE type = 'email.sent') FROM events WHERE project_id = $1`, projectID).Scan(&checked, &sent); err != nil {
		t.Fatal(err)
	}
	if checked != 0 || sent != 0 {
		t.Fatalf("after cancel suppression_checked=%d sent=%d, want 0/0 (batch commit never landed)", checked, sent)
	}
	if _, err := pool.Exec(ctx, `UPDATE emails SET updated_at = now() - interval '3 minutes' WHERE project_id = $1 AND status = 'sending'`, projectID); err != nil {
		t.Fatal(err)
	}
	second := &batchFakeProvider{sent: map[string]int{}}
	drainWorker(t, ctx, NewWorker(st, second, log, secret.Key{}, "", ""))
	for _, id := range ids {
		if got := second.sentCount(id); got != 1 {
			t.Fatalf("email %s handed off %d times after reclaim, want 1", id, got)
		}
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE project_id = $1 AND type = 'email.suppression_checked'`, projectID).Scan(&checked); err != nil {
		t.Fatal(err)
	}
	if checked != 4 {
		t.Fatalf("suppression_checked after reclaim=%d, want exactly 4", checked)
	}
}
