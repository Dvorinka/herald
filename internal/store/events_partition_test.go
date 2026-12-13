package store_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestEventsPartitionedByMonth(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	next := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1, 0)
	if err := s.EnsureEventPartitions(ctx, now.AddDate(0, 1, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO events (id, project_id, type, subject_type, subject_id, created_at)
		VALUES ('ev_partition_next', $1, 'email.sent', 'email', 'em_x', $2)`,
		p.ID, next.AddDate(0, 0, 3)); err != nil {
		t.Fatal(err)
	}
	var part string
	if err := pool.QueryRow(ctx, `SELECT tableoid::regclass::text FROM events WHERE id='ev_partition_next'`).Scan(&part); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("events_%04d_%02d", next.Year(), next.Month())
	if part != want {
		t.Fatalf("partition %q, want %q", part, want)
	}
	// Ensure is idempotent, and a normal event still reads back.
	if err := s.EnsureEventPartitions(ctx, now); err != nil {
		t.Fatal(err)
	}
	ev, err := s.RecordEvent(ctx, p.ID, "email.queued", "email", "em_y", nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetEvent(ctx, p.ID, ev.ID)
	if err != nil || got.Type != "email.queued" {
		t.Fatalf("recorded event: %+v err %v", got, err)
	}
}
