package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func sentEmail(t *testing.T, s *store.Store, projectID, to string) store.Email {
	t.Helper()
	text := "body"
	e, dup, err := s.CreateEmail(context.Background(), store.CreateEmailInput{
		ProjectID: projectID, Sender: "billing@example.com", Subject: "Hi", Text: &text, To: []string{to},
	})
	if err != nil || dup {
		t.Fatalf("create email: dup=%v err=%v", dup, err)
	}
	if err := s.MarkEmailSent(context.Background(), e.ID, "ses", "ses-msg-1", "250 ok"); err != nil {
		t.Fatalf("mark sent: %v", err)
	}
	return e
}

func emailStatus(t *testing.T, s *store.Store, id string) string {
	t.Helper()
	e, err := s.EmailByID(context.Background(), id)
	if err != nil {
		t.Fatalf("read email: %v", err)
	}
	return e.Status
}

func TestRecordDeliveryTransitions(t *testing.T) {
	pool := testdb.New(t)
	s := store.New(pool)
	projectID := emailProject(t, s)
	e := sentEmail(t, s, projectID, "a@example.com")
	ctx := context.Background()

	// sent → delayed → delivered → bounced are all legal forward moves.
	for _, kind := range []string{"delayed", "delivered", "bounced"} {
		applied, err := s.RecordDelivery(ctx, e.ID, store.DeliveryInput{Kind: kind, Class: "hard", Recipient: "a@example.com"})
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if !applied {
			t.Fatalf("%s: status did not move", kind)
		}
	}
	if got := emailStatus(t, s, e.ID); got != "bounced" {
		t.Fatalf("status = %q, want bounced", got)
	}

	// Terminal: a late delivered report is recorded as an event but does
	// not resurrect the status.
	applied, err := s.RecordDelivery(ctx, e.ID, store.DeliveryInput{Kind: "delivered"})
	if err != nil || applied {
		t.Fatalf("late delivered: applied=%v err=%v", applied, err)
	}
	if got := emailStatus(t, s, e.ID); got != "bounced" {
		t.Fatalf("status moved backwards: %q", got)
	}
}

func TestRecordDeliveryOnQueuedEmail(t *testing.T) {
	pool := testdb.New(t)
	s := store.New(pool)
	projectID := emailProject(t, s)
	text := "body"
	e, _, err := s.CreateEmail(context.Background(), store.CreateEmailInput{
		ProjectID: projectID, Sender: "billing@example.com", Subject: "Hi", Text: &text, To: []string{"a@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Queued mail has not reached a provider; feedback is audit-only.
	applied, err := s.RecordDelivery(context.Background(), e.ID, store.DeliveryInput{Kind: "bounced", Class: "hard", Recipient: "a@example.com"})
	if err != nil || applied {
		t.Fatalf("queued bounce: applied=%v err=%v", applied, err)
	}
	if got := emailStatus(t, s, e.ID); got != "queued" {
		t.Fatalf("status = %q, want queued", got)
	}
}

func TestRecordDeliveryMarksRecipient(t *testing.T) {
	pool := testdb.New(t)
	s := store.New(pool)
	projectID := emailProject(t, s)
	e := sentEmail(t, s, projectID, "a@example.com")
	ctx := context.Background()

	if _, err := s.RecordDelivery(ctx, e.ID, store.DeliveryInput{Kind: "bounced", Class: "hard", Recipient: "A@Example.com"}); err != nil {
		t.Fatal(err)
	}
	e, err := s.GetEmail(ctx, projectID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range e.Recipients {
		if r.Address == "a@example.com" {
			found = true
			if r.Status != "bounced" {
				t.Fatalf("recipient status = %q, want bounced", r.Status)
			}
		}
	}
	if !found {
		t.Fatal("recipient row missing")
	}
}

func TestCountRecentBounces(t *testing.T) {
	pool := testdb.New(t)
	s := store.New(pool)
	projectID := emailProject(t, s)
	ctx := context.Background()

	e1 := sentEmail(t, s, projectID, "soft@example.com")
	e2 := sentEmail(t, s, projectID, "soft@example.com")
	for _, e := range []store.Email{e1, e2} {
		if _, err := s.RecordDelivery(ctx, e.ID, store.DeliveryInput{Kind: "bounced", Class: "soft", Recipient: "soft@example.com"}); err != nil {
			t.Fatal(err)
		}
	}
	// A hard bounce of the same address does not count toward soft.
	e3 := sentEmail(t, s, projectID, "soft@example.com")
	if _, err := s.RecordDelivery(ctx, e3.ID, store.DeliveryInput{Kind: "bounced", Class: "hard", Recipient: "soft@example.com"}); err != nil {
		t.Fatal(err)
	}
	// A soft bounce for a different recipient does not count either.
	e4 := sentEmail(t, s, projectID, "other@example.com")
	if _, err := s.RecordDelivery(ctx, e4.ID, store.DeliveryInput{Kind: "bounced", Class: "soft", Recipient: "other@example.com"}); err != nil {
		t.Fatal(err)
	}

	n, err := s.CountRecentBounces(ctx, projectID, "soft@example.com", "soft", time.Now().Add(-7*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("CountRecentBounces = %d, want 2", n)
	}
}
