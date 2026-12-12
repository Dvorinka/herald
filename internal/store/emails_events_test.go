package store_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestScheduledClaimWritesQueuedBeforeAttempt(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	text := "scheduled"
	future := time.Now().Add(time.Hour)
	e, _, err := s.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: p.ID, Sender: "sender@example.com", Subject: "Scheduled", Text: &text,
		To: []string{"to@example.com"}, ScheduledAt: &future,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE emails SET scheduled_at = now() - interval '1 second' WHERE id = $1`, e.ID); err != nil {
		t.Fatal(err)
	}

	claimed, ok, err := s.ClaimEmail(ctx, "smtp")
	if err != nil || !ok {
		t.Fatalf("ClaimEmail claimed=%v err=%v", ok, err)
	}
	if claimed.ID != e.ID || claimed.Status != "sending" || claimed.Attempts != 1 {
		t.Fatalf("claimed %+v, want first sending attempt for %s", claimed, e.ID)
	}

	rows, err := pool.Query(ctx, `SELECT type FROM events WHERE subject_id = $1 AND project_id = $2 ORDER BY seq`, e.ID, p.ID)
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
	want := []string{"email.scheduled", "email.queued", "email.attempted"}
	if !reflect.DeepEqual(types, want) {
		t.Fatalf("event types %v, want %v", types, want)
	}
}

// A broadcast-tagged row queued first must not head-of-line block a
// transactional row queued behind it: ClaimEmail takes the transactional
// row first, then the broadcast row (FIFO within each class).
func TestClaimEmailPrefersTransactionalOverBroadcast(t *testing.T) {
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
	first, ok, err := s.ClaimEmail(ctx, "smtp")
	if err != nil || !ok {
		t.Fatalf("first ClaimEmail claimed=%v err=%v", ok, err)
	}
	if first.ID != tx.ID {
		t.Fatalf("first claim = %s, want transactional %s ahead of broadcast %s", first.ID, tx.ID, bc.ID)
	}
	second, ok, err := s.ClaimEmail(ctx, "smtp")
	if err != nil || !ok {
		t.Fatalf("second ClaimEmail claimed=%v err=%v", ok, err)
	}
	if second.ID != bc.ID {
		t.Fatalf("second claim = %s, want broadcast %s once transactional work is claimed", second.ID, bc.ID)
	}
}

func TestSuppressionTransitionEventIsRecordedOnceAndSurvivesSend(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	text := "body"
	e, _, err := s.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: p.ID, Sender: "sender@example.com", Subject: "Partial suppression", Text: &text,
		To: []string{"blocked@example.com", "allowed@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.ClaimEmail(ctx, "smtp"); err != nil || !ok {
		t.Fatalf("ClaimEmail claimed=%v err=%v", ok, err)
	}
	address := "blocked@example.com"
	suppression, err := s.CreateSuppression(ctx, p.ID, "manual", &address, nil, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	hits := map[string]store.Suppression{address: suppression}
	if err := s.SuppressRecipients(ctx, e.ID, hits); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkEmailSent(ctx, e.ID, "smtp", "sink-id", "250 Ok sink-id"); err != nil {
		t.Fatal(err)
	}
	if err := s.SuppressRecipients(ctx, e.ID, hits); err != nil {
		t.Fatal(err)
	}

	var suppressedStatus, allowedStatus string
	if err := pool.QueryRow(ctx, `SELECT status FROM email_recipients WHERE email_id = $1 AND address = $2`, e.ID, address).Scan(&suppressedStatus); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT status FROM email_recipients WHERE email_id = $1 AND address = $2`, e.ID, "allowed@example.com").Scan(&allowedStatus); err != nil {
		t.Fatal(err)
	}
	var suppressedEvents, sentEvents int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.suppressed' AND data->>'recipient' = $2`, e.ID, address).Scan(&suppressedEvents); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.sent'`, e.ID).Scan(&sentEvents); err != nil {
		t.Fatal(err)
	}
	if suppressedStatus != "suppressed" || allowedStatus != "sent" || suppressedEvents != 1 || sentEvents != 1 {
		t.Fatalf("recipient statuses suppressed=%s allowed=%s events suppressed=%d sent=%d, want suppressed/sent/1/1", suppressedStatus, allowedStatus, suppressedEvents, sentEvents)
	}
}
