package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestRefreshAndListEventRollups(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	yesterday := now.AddDate(0, 0, -1)
	ins := func(id, typ, subject string, at time.Time) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO events (id, project_id, type, subject_type, subject_id, created_at) VALUES ($1,$2,$3,'email',$4,$5)`, id, p.ID, typ, subject, at); err != nil {
			t.Fatal(err)
		}
	}
	ins("ev_r1", "email.sent", "em_1", yesterday)
	ins("ev_r2", "email.sent", "em_1", yesterday) // same subject: distinct count 1
	ins("ev_r3", "email.sent", "em_2", yesterday)
	ins("ev_r4", "email.bounced", "em_1", yesterday)
	ins("ev_r5", "email.delivered", "em_3", now)
	ins("ev_r6", "domain.verified", "dom_1", yesterday) // not a rollup type

	if err := s.RefreshEventRollups(ctx, now); err != nil {
		t.Fatal(err)
	}
	days, err := s.ListEventRollups(ctx, p.ID, yesterday, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(days) != 2 {
		t.Fatalf("days = %d, want 2 (%+v)", len(days), days)
	}
	if days[0].Sent != 2 || days[0].Bounced != 1 {
		t.Fatalf("yesterday = %+v, want sent=2 bounced=1", days[0])
	}
	if days[1].Delivered != 1 {
		t.Fatalf("today = %+v, want delivered=1", days[1])
	}
	// Idempotent: a second refresh replaces, not doubles.
	if err := s.RefreshEventRollups(ctx, now); err != nil {
		t.Fatal(err)
	}
	days, err = s.ListEventRollups(ctx, p.ID, yesterday, now)
	if err != nil || len(days) != 2 || days[0].Sent != 2 {
		t.Fatalf("after re-refresh days=%+v err=%v", days, err)
	}
}
