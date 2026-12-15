package store_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestEraseContactRedactsWebhookDeliveryBodies(t *testing.T) {
	ctx := context.Background()
	s := store.New(testdb.New(t))
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateWebhookEndpoint(ctx, p.ID, "https://example.com/hook", "test", []string{"contact.*"}, nil, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	ct, err := s.CreateContact(ctx, p.ID, "ada@example.com", json.RawMessage(`{}`), store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	// The queued contact.created delivery carries the plaintext address.
	deliveries, _, err := func() ([]store.WebhookDelivery, string, error) {
		eps, err := s.ListWebhookEndpoints(ctx, p.ID)
		if err != nil || len(eps) != 1 {
			return nil, "", err
		}
		return s.ListWebhookDeliveries(ctx, p.ID, eps[0].ID, "", 10)
	}()
	if err != nil || len(deliveries) != 1 {
		t.Fatalf("deliveries before erasure: len=%d err=%v", len(deliveries), err)
	}
	if !strings.Contains(deliveries[0].RequestBody, "ada@example.com") {
		t.Fatalf("pre-erasure body lacks plaintext (test setup broken): %s", deliveries[0].RequestBody)
	}
	deliveryID := deliveries[0].ID

	res, err := s.EraseContact(ctx, p.ID, ct.ID, false, store.EventActor{})
	if err != nil || !res.Erased {
		t.Fatalf("erase: %+v err=%v", res, err)
	}
	body, err := s.WebhookDeliveryRequestBody(ctx, deliveryID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(body, "ada@example.com") {
		t.Fatalf("erased delivery body still carries plaintext: %s", body)
	}
	sum := sha256.Sum256([]byte("ada@example.com"))
	if !strings.Contains(body, hex.EncodeToString(sum[:])) {
		t.Fatalf("erased delivery body lacks email_sha256 %s: %s", hex.EncodeToString(sum[:]), body)
	}
	// The stored delivery rows agree (the dispatcher-facing read path):
	// erasure also queues the hash-only contact.erased delivery, so
	// assert over every row instead of expecting exactly one.
	stored, _, err := s.ListWebhookDeliveries(ctx, p.ID, deliveries[0].EndpointID, "", 10)
	if err != nil || len(stored) == 0 {
		t.Fatalf("stored deliveries after erasure: %+v err=%v", stored, err)
	}
	for _, d := range stored {
		if strings.Contains(d.RequestBody, "ada@example.com") {
			t.Fatalf("stored %s delivery still carries plaintext: %s", d.EventType, d.RequestBody)
		}
	}
}

func TestEraseContactBounceSuppressionIsRecipientSpecific(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	good, err := s.CreateContact(ctx, p.ID, "good@example.com", json.RawMessage(`{}`), store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	bad, err := s.CreateContact(ctx, p.ID, "bad@example.com", json.RawMessage(`{}`), store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	// One two-recipient email whose overall status is bounced, where
	// ONLY bad@example.com is the bouncing recipient.
	if _, err := pool.Exec(ctx, `
		INSERT INTO emails (id, project_id, status, sender, subject, sent_at)
		VALUES ('em_recip1', $1, 'bounced', 'noreply@acme.test', 'Hi', now())`, p.ID); err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct{ addr, status string }{
		{"good@example.com", "delivered"},
		{"bad@example.com", "bounced"},
	} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO email_recipients (email_id, kind, address, status)
			VALUES ('em_recip1', 'to', $1, $2)`, r.addr, r.status); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO events (id, project_id, type, subject_type, subject_id, data)
		VALUES ('ev_recip1', $1, 'email.bounced', 'email', 'em_recip1', '{"recipient":"bad@example.com"}')`, p.ID); err != nil {
		t.Fatal(err)
	}

	// Erasing the good recipient must NOT preserve a bounce suppression.
	res, err := s.EraseContact(ctx, p.ID, good.ID, true, store.EventActor{})
	if err != nil || !res.Erased {
		t.Fatalf("erase good: %+v err=%v", res, err)
	}
	if res.SuppressionPreserved {
		t.Fatal("good recipient got a preserved suppression from another recipient's bounce")
	}
	hits, err := s.SuppressedAddresses(ctx, p.ID, []string{"good@example.com", "bad@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := hits["good@example.com"]; ok {
		t.Fatal("good@example.com suppressed after erasure")
	}

	// Erasing the bouncing recipient DOES preserve its suppression.
	res, err = s.EraseContact(ctx, p.ID, bad.ID, true, store.EventActor{})
	if err != nil || !res.Erased {
		t.Fatalf("erase bad: %+v err=%v", res, err)
	}
	if !res.SuppressionPreserved {
		t.Fatal("bad recipient bounce suppression not preserved")
	}
	hits, err = s.SuppressedAddresses(ctx, p.ID, []string{"bad@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := hits["bad@example.com"]; !ok {
		t.Fatal("bad@example.com not suppressed after erasure")
	}
}
