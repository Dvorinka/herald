package outbox

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type warmupFakeProvider struct {
	mu       sync.Mutex
	messages []provider.Message
}

func (p *warmupFakeProvider) Name() string { return "direct" }
func (p *warmupFakeProvider) Send(_ context.Context, msg provider.Message) (string, error) {
	p.mu.Lock()
	p.messages = append(p.messages, msg)
	p.mu.Unlock()
	return "direct:fake", nil
}
func (p *warmupFakeProvider) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.messages)
}

func TestDirectWarmupDomainCapKeepsOverflowQueuedUntilNextUTCWindow(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	p, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := st.CreateDirectWarmupSchedule(ctx, p.ID, "domain", "example.net", now, 1, 0, 1, true); err != nil {
		t.Fatal(err)
	}
	mk := func(to string) store.Email {
		text := "hello"
		e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{ProjectID: p.ID, Sender: "sender@example.com", Subject: "Warmup", Text: &text, To: []string{to}})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	first := mk("one@example.net")
	second := mk("two@example.net")

	fake := &warmupFakeProvider{}
	w := NewWorker(st, fake, slog.New(slog.NewTextHandler(io.Discard, nil)), secret.Key{}, "", "", WithDeliveryConcurrency(1))
	defer w.Close()
	processed, err := w.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("first ProcessOnce = %v, %v", processed, err)
	}
	processed, err = w.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("second ProcessOnce = %v, %v", processed, err)
	}
	if got := fake.count(); got != 1 {
		t.Fatalf("provider sends = %d, want 1 (cap 1/day)", got)
	}
	gotFirst, err := st.GetEmail(ctx, p.ID, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotFirst.Status != "sent" {
		t.Fatalf("first status = %s, want sent", gotFirst.Status)
	}
	gotSecond, err := st.GetEmail(ctx, p.ID, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotSecond.Status != "queued" || gotSecond.Attempts != 0 || gotSecond.LastError != nil {
		t.Fatalf("second status=%s attempts=%d last_error=%v, want queued/0/nil", gotSecond.Status, gotSecond.Attempts, gotSecond.LastError)
	}
	next := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC)
	var nextAttempt time.Time
	if err := pool.QueryRow(ctx, `SELECT next_attempt_at FROM emails WHERE id = $1`, second.ID).Scan(&nextAttempt); err != nil {
		t.Fatal(err)
	}
	if nextAttempt.UTC().Before(next.Add(-time.Second)) || nextAttempt.UTC().After(next.Add(time.Second)) {
		t.Fatalf("second next_attempt_at = %s, want next UTC midnight %s", nextAttempt, next)
	}
	// Tomorrow's window is not claimable yet, so a third pass claims nothing.
	processed, err = w.ProcessOnce(ctx)
	if err != nil || processed {
		t.Fatalf("third ProcessOnce = %v, %v (want no claim before next window)", processed, err)
	}
	// The next UTC window has a fresh counter and admits again.
	allowed, _, _, err := st.ReserveDirectWarmup(ctx, p.ID, nil, []string{"example.net"}, next.Add(time.Minute))
	if err != nil || !allowed {
		t.Fatalf("next-day reservation = %v, %v; want allowed", allowed, err)
	}
}

func TestDirectWarmupPerIPCapSelectsBoundIPAndQueuesOverflow(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	p, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := st.CreateDirectWarmupSchedule(ctx, p.ID, "ip", "203.0.113.5", now, 1, 0, 1, true); err != nil {
		t.Fatal(err)
	}
	mk := func(to string) store.Email {
		text := "hello"
		e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{ProjectID: p.ID, Sender: "sender@example.com", Subject: "Warmup IP", Text: &text, To: []string{to}})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	first := mk("one@example.org")
	second := mk("two@example.org")
	fake := &warmupFakeProvider{}
	w := NewWorker(st, fake, slog.New(slog.NewTextHandler(io.Discard, nil)), secret.Key{}, "", "", WithDeliveryConcurrency(1), WithDirectBind("203.0.113.5"))
	defer w.Close()
	if processed, err := w.ProcessOnce(ctx); err != nil || !processed {
		t.Fatalf("first ProcessOnce = %v, %v", processed, err)
	}
	if processed, err := w.ProcessOnce(ctx); err != nil || !processed {
		t.Fatalf("second ProcessOnce = %v, %v", processed, err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.messages) != 1 || fake.messages[0].LocalAddr != "203.0.113.5" {
		t.Fatalf("provider messages = %+v, want one with LocalAddr 203.0.113.5", fake.messages)
	}
	gotFirst, _ := st.GetEmail(ctx, p.ID, first.ID)
	gotSecond, _ := st.GetEmail(ctx, p.ID, second.ID)
	if gotFirst.Status != "sent" || gotSecond.Status != "queued" {
		t.Fatalf("statuses = %s/%s, want sent/queued", gotFirst.Status, gotSecond.Status)
	}
}
