package outbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// batchFakeProvider is the concurrency-test provider: it records every
// successful handoff, tracks how many sends were in flight at once, and
// can hold sends open on a release gate (or a delay) so batch claiming
// and delivery overlap deterministically.
type batchFakeProvider struct {
	name    string
	delay   time.Duration
	release chan struct{}

	entered     atomic.Int64
	inFlight    atomic.Int64
	maxInFlight atomic.Int64

	mu   sync.Mutex
	sent map[string]int
}

func (p *batchFakeProvider) Name() string {
	if p.name != "" {
		return p.name
	}
	return "fake"
}

func (p *batchFakeProvider) Send(ctx context.Context, msg provider.Message) (string, error) {
	p.entered.Add(1)
	cur := p.inFlight.Add(1)
	for {
		max := p.maxInFlight.Load()
		if cur <= max || p.maxInFlight.CompareAndSwap(max, cur) {
			break
		}
	}
	defer p.inFlight.Add(-1)
	if p.release != nil {
		select {
		case <-p.release:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	} else if p.delay > 0 {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(p.delay):
		}
	}
	p.mu.Lock()
	p.sent[msg.ID]++
	p.mu.Unlock()
	return "fake:" + msg.ID, nil
}

func (p *batchFakeProvider) sentCount(id string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sent[id]
}

func (p *batchFakeProvider) totalSent() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, c := range p.sent {
		n += c
	}
	return n
}

func seedBatchEmails(t *testing.T, ctx context.Context, st *store.Store, projectID string, n int, to func(i int) string) []string {
	t.Helper()
	text := "batch body"
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
			ProjectID: projectID, Sender: "sender@example.com", Subject: fmt.Sprintf("batch %d", i),
			Text: &text, To: []string{to(i)},
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, e.ID)
	}
	return ids
}

func batchProject(t *testing.T, ctx context.Context, st *store.Store) string {
	t.Helper()
	proj, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	return proj.ID
}

func drainWorker(t *testing.T, ctx context.Context, w *Worker) {
	t.Helper()
	for range 10000 {
		processed, err := w.ProcessOnce(ctx)
		if err != nil {
			t.Fatalf("ProcessOnce: %v", err)
		}
		if !processed {
			return
		}
	}
	t.Fatal("worker did not drain the queue")
}

func waitForEntered(t *testing.T, p *batchFakeProvider, want int64) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if p.entered.Load() >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("provider entered %d sends, want at least %d", p.entered.Load(), want)
}

// One worker with a delivery pool drains a batch: every email is handed
// off exactly once, deliveries really overlap (but never beyond the
// pool bound), and the per-email event trail is the sequential one.
func TestWorkerBatchDeliversEachEmailExactlyOnce(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := batchProject(t, ctx, st)

	const n = 24
	ids := seedBatchEmails(t, ctx, st, projectID, n, func(i int) string {
		return fmt.Sprintf("to%d@example.net", i)
	})

	fake := &batchFakeProvider{delay: 25 * time.Millisecond, sent: map[string]int{}}
	w := NewWorker(st, fake, slog.New(slog.NewTextHandler(io.Discard, nil)), secret.Key{}, "", "", WithDeliveryConcurrency(8))
	drainWorker(t, ctx, w)

	for _, id := range ids {
		if got := fake.sentCount(id); got != 1 {
			t.Fatalf("email %s handed off %d times, want exactly 1", id, got)
		}
	}
	if max := fake.maxInFlight.Load(); max < 2 || max > 8 {
		t.Fatalf("max concurrent sends = %d, want >1 and <= pool bound 8", max)
	}
	var sentEmails, sentEvents, attemptedEvents, suppressionEvents int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM emails WHERE project_id = $1 AND status = 'sent'`, projectID).Scan(&sentEmails); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE project_id = $1 AND type = 'email.sent'`, projectID).Scan(&sentEvents); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE project_id = $1 AND type = 'email.attempted'`, projectID).Scan(&attemptedEvents); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE project_id = $1 AND type = 'email.suppression_checked'`, projectID).Scan(&suppressionEvents); err != nil {
		t.Fatal(err)
	}
	if sentEmails != n || sentEvents != n || attemptedEvents != n || suppressionEvents != n {
		t.Fatalf("sent=%d sent_events=%d attempted=%d suppression_checked=%d, want %d each", sentEmails, sentEvents, attemptedEvents, suppressionEvents, n)
	}
}

// Pool 1 is the sequential fallback: each ProcessOnce handles exactly
// one email, one at a time, as before bounded concurrency existed.
func TestWorkerConcurrencyOneIsSequential(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := batchProject(t, ctx, st)

	const n = 6
	ids := seedBatchEmails(t, ctx, st, projectID, n, func(i int) string {
		return fmt.Sprintf("seq%d@example.net", i)
	})

	fake := &batchFakeProvider{delay: 5 * time.Millisecond, sent: map[string]int{}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	w := NewWorker(st, fake, log, secret.Key{}, "", "", WithDeliveryConcurrency(1))
	if got := NewWorker(st, fake, log, secret.Key{}, "", "", WithDeliveryConcurrency(0)).concurrency; got != 1 {
		t.Fatalf("WithDeliveryConcurrency(0) clamped to %d, want 1", got)
	}

	for done := 0; done < n; done++ {
		processed, err := w.ProcessOnce(ctx)
		if err != nil || !processed {
			t.Fatalf("call %d ProcessOnce processed=%v err=%v", done, processed, err)
		}
		var sent, queued int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM emails WHERE project_id = $1 AND status = 'sent'`, projectID).Scan(&sent); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM emails WHERE project_id = $1 AND status = 'queued'`, projectID).Scan(&queued); err != nil {
			t.Fatal(err)
		}
		if sent != done+1 || queued != n-done-1 {
			t.Fatalf("after call %d sent=%d queued=%d, want exactly one more sent", done, sent, queued)
		}
	}
	if processed, err := w.ProcessOnce(ctx); processed || err != nil {
		t.Fatalf("drained ProcessOnce processed=%v err=%v, want false/nil", processed, err)
	}
	if max := fake.maxInFlight.Load(); max != 1 {
		t.Fatalf("max concurrent sends = %d, want 1", max)
	}
	for _, id := range ids {
		if got := fake.sentCount(id); got != 1 {
			t.Fatalf("email %s handed off %d times, want exactly 1", id, got)
		}
	}
}

// The direct per-destination cap (store.DirectPerDestinationConcurrency)
// still binds when one worker claims a batch: with sends held open,
// at most that many emails to the busy destination may be in flight,
// and the rest stay queued until a slot frees.
func TestWorkerBatchDirectPerDestinationCapUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := batchProject(t, ctx, st)

	const n = 8
	ids := seedBatchEmails(t, ctx, st, projectID, n, func(i int) string {
		return fmt.Sprintf("to%d@alpha.test", i)
	})

	// The instance provider's name is what ClaimEmail sees ("direct"),
	// so the direct cap and fairness rules apply to these claims even
	// though the fake stands in for the transport.
	fake := &batchFakeProvider{name: "direct", release: make(chan struct{}), sent: map[string]int{}}
	w := NewWorker(st, fake, slog.New(slog.NewTextHandler(io.Discard, nil)), secret.Key{}, "", "", WithDeliveryConcurrency(8))

	type result struct {
		processed bool
		err       error
	}
	done := make(chan result, 1)
	go func() {
		processed, err := w.ProcessOnce(ctx)
		done <- result{processed, err}
	}()

	// Sends are held on the gate, so the in-flight count settles at the
	// cap: a cap-ignoring batch claim would push it to all 8.
	waitForEntered(t, fake, store.DirectPerDestinationConcurrency)
	time.Sleep(300 * time.Millisecond)
	if entered := fake.entered.Load(); entered != store.DirectPerDestinationConcurrency {
		t.Fatalf("provider entered %d sends, want the direct cap %d", entered, store.DirectPerDestinationConcurrency)
	}
	var sending, queued int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE e.status = 'sending'), count(*) FILTER (WHERE e.status = 'queued')
		FROM emails e JOIN email_recipients r ON r.email_id = e.id
		WHERE e.project_id = $1 AND r.address LIKE '%@alpha.test'`, projectID).Scan(&sending, &queued); err != nil {
		t.Fatal(err)
	}
	if sending != store.DirectPerDestinationConcurrency || queued != n-store.DirectPerDestinationConcurrency {
		t.Fatalf("sending=%d queued=%d, want cap=%d sending and the rest queued", sending, queued, store.DirectPerDestinationConcurrency)
	}

	close(fake.release)
	select {
	case res := <-done:
		if !res.processed || res.err != nil {
			t.Fatalf("first batch processed=%v err=%v", res.processed, res.err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("first batch did not return after releasing the gate")
	}

	// The freed cap lets the rest drain, each exactly once.
	drainWorker(t, ctx, w)
	for _, id := range ids {
		if got := fake.sentCount(id); got != 1 {
			t.Fatalf("email %s handed off %d times, want exactly 1", id, got)
		}
	}
	var sent int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM emails WHERE project_id = $1 AND status = 'sent'`, projectID).Scan(&sent); err != nil {
		t.Fatal(err)
	}
	if sent != n {
		t.Fatalf("sent=%d, want %d", sent, n)
	}
}

// Cancelling ctx mid-batch stops new claims and aborts in-flight
// handoffs before any of them is accepted; claimed-but-unsent rows stay
// in 'sending' and are delivered exactly once after the existing
// two-minute lease reclaim makes them claimable again (the test
// backdates updated_at instead of waiting out the lease).
func TestWorkerBatchContextCancelLeavesRowsReclaimable(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := batchProject(t, ctx, st)

	const n = 8
	const poolSize = 4
	ids := seedBatchEmails(t, ctx, st, projectID, n, func(i int) string {
		return fmt.Sprintf("cancel%d@example.net", i)
	})

	fake := &batchFakeProvider{release: make(chan struct{}), sent: map[string]int{}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	w := NewWorker(st, fake, log, secret.Key{}, "", "", WithDeliveryConcurrency(poolSize))

	batchCtx, cancel := context.WithCancel(ctx)
	type result struct {
		processed bool
		err       error
	}
	done := make(chan result, 1)
	go func() {
		processed, err := w.ProcessOnce(batchCtx)
		done <- result{processed, err}
	}()
	waitForEntered(t, fake, poolSize)
	cancel()

	select {
	case res := <-done:
		if !res.processed {
			t.Fatal("cancelled batch reported processed=false, want true (emails were claimed)")
		}
		if !errors.Is(res.err, context.Canceled) {
			t.Fatalf("cancelled batch err=%v, want context.Canceled", res.err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("cancelled batch did not return")
	}

	if got := fake.totalSent(); got != 0 {
		t.Fatalf("provider accepted %d sends from the cancelled batch, want 0", got)
	}
	var sending, queued int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE status = 'sending'), count(*) FILTER (WHERE status = 'queued')
		FROM emails WHERE project_id = $1`, projectID).Scan(&sending, &queued); err != nil {
		t.Fatal(err)
	}
	if sending != poolSize || queued != n-poolSize {
		t.Fatalf("after cancel sending=%d queued=%d, want %d claimed-but-unsent in sending and %d queued", sending, queued, poolSize, n-poolSize)
	}

	// Lease expiry, backdated: the claimed rows become claimable again.
	if _, err := pool.Exec(ctx, `
		UPDATE emails SET updated_at = now() - interval '3 minutes'
		WHERE project_id = $1 AND status = 'sending'`, projectID); err != nil {
		t.Fatal(err)
	}

	second := &batchFakeProvider{sent: map[string]int{}}
	w2 := NewWorker(st, second, log, secret.Key{}, "", "")
	drainWorker(t, ctx, w2)

	for _, id := range ids {
		if got := fake.sentCount(id) + second.sentCount(id); got != 1 {
			t.Fatalf("email %s handed off %d times across both workers, want exactly 1", id, got)
		}
	}
	var sent, reclaimedAttempts int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM emails WHERE project_id = $1 AND status = 'sent'`, projectID).Scan(&sent); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM emails WHERE project_id = $1 AND attempts = 2`, projectID).Scan(&reclaimedAttempts); err != nil {
		t.Fatal(err)
	}
	if sent != n {
		t.Fatalf("sent=%d, want %d after reclaim", sent, n)
	}
	if reclaimedAttempts != poolSize {
		t.Fatalf("rows with attempts=2: %d, want the %d reclaimed claims", reclaimedAttempts, poolSize)
	}
}
