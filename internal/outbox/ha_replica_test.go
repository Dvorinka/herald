package outbox

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// countingProvider records every handoff by email id. The small delay
// keeps a claimed send in flight while the other replica claims, which
// is the interleaving a double-claim bug needs.
type countingProvider struct {
	mu    sync.Mutex
	sent  map[string]int
	delay time.Duration
}

func (p *countingProvider) Name() string { return "fake" }

func (p *countingProvider) Send(ctx context.Context, msg provider.Message) (string, error) {
	if p.delay > 0 {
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

// TestHAReplicaWorkersSendEachEmailOnce is the multi-replica proof for
// the outbox: two Worker instances on separate pools (the in-process
// stand-in for two processes — claims and leases live in Postgres, so
// sharing a database is sharing everything that matters) drain the same
// due queue concurrently. Each email must be handed off exactly once:
// no double-send, none lost.
func TestHAReplicaWorkersSendEachEmailOnce(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	a := store.New(pool)
	_, _, _, err := a.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	var projectID string
	if err := pool.QueryRow(ctx, `SELECT id FROM projects WHERE slug = 'acme'`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}

	const n = 24
	want := map[string]bool{}
	for i := 0; i < n; i++ {
		text := fmt.Sprintf("replica proof %d", i)
		e, _, err := a.CreateEmail(ctx, store.CreateEmailInput{
			ProjectID: projectID, Sender: "sender@example.com", Subject: "replica proof",
			Text: &text, To: []string{"to@example.com"},
		})
		if err != nil {
			t.Fatal(err)
		}
		want[e.ID] = true
	}

	poolB, err := pgxpool.NewWithConfig(ctx, pool.Config())
	if err != nil {
		t.Fatal(err)
	}
	defer poolB.Close()
	b := store.New(poolB)

	fake := &countingProvider{sent: map[string]int{}, delay: 2 * time.Millisecond}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	workers := []*Worker{
		NewWorker(a, fake, log, secret.Key{}, "", ""),
		NewWorker(b, fake, log, secret.Key{}, "", ""),
	}

	var wg sync.WaitGroup
	for _, w := range workers {
		wg.Add(1)
		go func(w *Worker) {
			defer wg.Done()
			for {
				processed, err := w.ProcessOnce(ctx)
				if err != nil {
					t.Error(err)
					return
				}
				if !processed {
					return
				}
			}
		}(w)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("replica workers did not drain the queue")
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.sent) != n {
		t.Fatalf("provider handed %d distinct emails, want %d", len(fake.sent), n)
	}
	for id := range want {
		if fake.sent[id] != 1 {
			t.Fatalf("email %s handed off %d times, want exactly 1", id, fake.sent[id])
		}
	}
	var sentEmails, sentEvents int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM emails WHERE project_id = $1 AND status = 'sent'`, projectID).Scan(&sentEmails); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE project_id = $1 AND type = 'email.sent'`, projectID).Scan(&sentEvents); err != nil {
		t.Fatal(err)
	}
	if sentEmails != n || sentEvents != n {
		t.Fatalf("sent emails=%d sent events=%d, want %d/%d", sentEmails, sentEvents, n, n)
	}
}
