package store_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func emailEventMessageID(t *testing.T, ctx context.Context, pool *pgxpool.Pool, emailID, eventType string) string {
	t.Helper()
	var mid string
	err := pool.QueryRow(ctx, `
		SELECT coalesce(data->>'message_id', '')
		FROM events WHERE subject_id = $1 AND type = $2
		ORDER BY seq DESC LIMIT 1`, emailID, eventType).Scan(&mid)
	if err != nil {
		t.Fatalf("read %s event message_id: %v", eventType, err)
	}
	return mid
}

func TestOutboundEventsCarryMessageID(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	projectID := emailProject(t, s)
	text := "body"

	// email.queued from creation.
	queuedMID := "<inv-event-queued@mail.invico.org>"
	queued, dup, err := s.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "billing@example.com", MessageID: queuedMID,
		Subject: "Queued", Text: &text, To: []string{"a@example.com"},
	})
	if err != nil || dup {
		t.Fatalf("create queued: dup=%v err=%v", dup, err)
	}
	if queued.MessageID != queuedMID {
		t.Fatalf("stored MessageID = %q, want %q", queued.MessageID, queuedMID)
	}
	if got := emailEventMessageID(t, ctx, pool, queued.ID, "email.queued"); got != queuedMID {
		t.Fatalf("email.queued message_id = %q, want %q", got, queuedMID)
	}

	// email.sent.
	if err := s.MarkEmailSent(ctx, queued.ID, "ses", "ses-msg-1", "250 ok"); err != nil {
		t.Fatal(err)
	}
	if got := emailEventMessageID(t, ctx, pool, queued.ID, "email.sent"); got != queuedMID {
		t.Fatalf("email.sent message_id = %q, want %q", got, queuedMID)
	}

	// email.failed.
	failedMID := "<inv-event-failed@mail.invico.org>"
	failed, _, err := s.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "billing@example.com", MessageID: failedMID,
		Subject: "Failed", Text: &text, To: []string{"b@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkEmailFailed(ctx, failed.ID, "The provider rejected the message.", "550 no"); err != nil {
		t.Fatal(err)
	}
	if got := emailEventMessageID(t, ctx, pool, failed.ID, "email.failed"); got != failedMID {
		t.Fatalf("email.failed message_id = %q, want %q", got, failedMID)
	}

	// email.suppressed from the terminal transition.
	suppressedMID := "<inv-event-suppressed@mail.invico.org>"
	suppressed, _, err := s.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "billing@example.com", MessageID: suppressedMID,
		Subject: "Suppressed", Text: &text, To: []string{"c@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkEmailSuppressed(ctx, suppressed.ID, "Suppressed by operator"); err != nil {
		t.Fatal(err)
	}
	if got := emailEventMessageID(t, ctx, pool, suppressed.ID, "email.suppressed"); got != suppressedMID {
		t.Fatalf("email.suppressed message_id = %q, want %q", got, suppressedMID)
	}

	// email.suppressed per-recipient write from SuppressRecipients.
	dropMID := "<inv-event-drop@mail.invico.org>"
	dropped, _, err := s.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "billing@example.com", MessageID: dropMID,
		Subject: "Drop", Text: &text, To: []string{"d@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	hits := map[string]store.Suppression{"d@example.com": {Reason: "manual"}}
	if err := s.SuppressRecipients(ctx, dropped.ID, hits); err != nil {
		t.Fatal(err)
	}
	if got := emailEventMessageID(t, ctx, pool, dropped.ID, "email.suppressed"); got != dropMID {
		t.Fatalf("recipient email.suppressed message_id = %q, want %q", got, dropMID)
	}
}

func TestRecordDeliveryWebhookPayloadCarriesMessageID(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	projectID := emailProject(t, s)
	createEndpoint(t, s, projectID, []string{"email.*"})
	mid := "<inv-delivery-1@mail.invico.org>"
	text := "body"
	e, dup, err := s.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "billing@example.com", MessageID: mid,
		Subject: "Delivery", Text: &text, To: []string{"a@example.com"},
	})
	if err != nil || dup {
		t.Fatalf("create: dup=%v err=%v", dup, err)
	}
	if err := s.MarkEmailSent(ctx, e.ID, "ses", "ses-msg-1", "250 ok"); err != nil {
		t.Fatal(err)
	}

	applied, err := s.RecordDelivery(ctx, e.ID, store.DeliveryInput{
		Kind: "delivered", Recipient: "a@example.com", Detail: "250 2.0.0 OK",
		Data: map[string]any{"provider_message_id": "ses-delivered-1"},
	})
	if err != nil || !applied {
		t.Fatalf("delivered: applied=%v err=%v", applied, err)
	}
	applied, err = s.RecordDelivery(ctx, e.ID, store.DeliveryInput{
		Kind: "bounced", Class: "hard", Recipient: "a@example.com", Detail: "550 5.1.1 user unknown",
		Data: map[string]any{"provider_message_id": "ses-bounced-1"},
	})
	if err != nil || !applied {
		t.Fatalf("bounced: applied=%v err=%v", applied, err)
	}

	type payload struct {
		Type string `json:"type"`
		Data struct {
			SubjectType string         `json:"subject_type"`
			SubjectID   string         `json:"subject_id"`
			Fields      map[string]any `json:"fields"`
		} `json:"data"`
	}
	check := func(eventType, providerMessageID string, wantBounceClass bool) {
		t.Helper()
		bodies := deliveryBodies(t, ctx, pool, projectID, eventType)
		if len(bodies) != 1 {
			t.Fatalf("%s deliveries = %d, want 1", eventType, len(bodies))
		}
		var got payload
		if err := json.Unmarshal([]byte(bodies[0]), &got); err != nil {
			t.Fatalf("decode %s body: %v", eventType, err)
		}
		if got.Type != eventType || got.Data.SubjectID != e.ID || got.Data.SubjectType != "email" {
			t.Fatalf("%s payload envelope = %+v", eventType, got)
		}
		fields := got.Data.Fields
		if fields["message_id"] != mid {
			t.Fatalf("%s fields.message_id = %v, want %q", eventType, fields["message_id"], mid)
		}
		if fields["recipient"] != "a@example.com" {
			t.Fatalf("%s fields.recipient = %v, want a@example.com", eventType, fields["recipient"])
		}
		if fields["provider_message_id"] != providerMessageID {
			t.Fatalf("%s fields.provider_message_id = %v, want %q", eventType, fields["provider_message_id"], providerMessageID)
		}
		if detail, _ := fields["detail"].(string); detail == "" {
			t.Fatalf("%s fields.detail missing: %v", eventType, fields)
		}
		if wantBounceClass && fields["bounce_class"] != "hard" {
			t.Fatalf("%s fields.bounce_class = %v, want hard", eventType, fields["bounce_class"])
		}
	}
	check("email.delivered", "ses-delivered-1", false)
	check("email.bounced", "ses-bounced-1", true)
}
