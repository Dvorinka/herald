package store_test

import (
	"context"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestQueueMetricsAndPoolStat(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)

	// Empty instance: all five channels present at zero.
	got, err := s.QueueMetrics(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("channels=%d, want 5 (%v)", len(got), got)
	}
	for _, m := range got {
		if m.Depth != 0 || m.OldestAgeSeconds != 0 {
			t.Fatalf("empty %s: depth=%d age=%v, want 0/0", m.Channel, m.Depth, m.OldestAgeSeconds)
		}
	}

	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO emails (id, project_id, status, sender, subject, created_at, next_attempt_at)
		VALUES ('em_old', $1, 'queued', 'a@example.com', 'old', now() - interval '75 seconds', now() - interval '75 seconds'),
		       ('em_new', $1, 'sending', 'a@example.com', 'new', now() - interval '5 seconds', now() - interval '5 seconds')`, p.ID); err != nil {
		t.Fatal(err)
	}

	got, err = s.QueueMetrics(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var email store.QueueMetric
	for _, m := range got {
		if m.Channel == "email" {
			email = m
		}
	}
	if email.Depth != 2 {
		t.Fatalf("email depth=%d, want 2", email.Depth)
	}
	if email.OldestAgeSeconds < 70 {
		t.Fatalf("email oldest age=%.1fs, want >= 70s", email.OldestAgeSeconds)
	}

	ps := s.PoolStat()
	if ps.MaxConns <= 0 {
		t.Fatalf("pool max conns=%d, want > 0", ps.MaxConns)
	}
	if ps.TotalConns < 1 {
		t.Fatalf("pool total conns=%d, want >= 1 against a live pool", ps.TotalConns)
	}
	if ps.IdleConns+ps.AcquiredConns > ps.TotalConns {
		t.Fatalf("idle %d + acquired %d > total %d", ps.IdleConns, ps.AcquiredConns, ps.TotalConns)
	}

	// A store around no pool reports zeroes instead of panicking (the
	// api metrics tests build routers that way).
	empty := store.New(nil)
	got, err = empty.QueueMetrics(ctx)
	if err != nil || len(got) != 5 {
		t.Fatalf("nil-pool QueueMetrics=%v err=%v, want 5 zero channels", got, err)
	}
	if ps := empty.PoolStat(); ps != (store.PoolStat{}) {
		t.Fatalf("nil-pool PoolStat=%+v, want zero", ps)
	}
}
