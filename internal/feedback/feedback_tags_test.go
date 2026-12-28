package feedback

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestApplyCarriesEmailTagsIntoDeliveryEvent(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	ctx := context.Background()
	project, _, _, err := st.CreateProject(ctx, "tags-test", "Tags Test", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	text := "body"
	email, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: project.ID, Sender: "billing@example.com", Subject: "Invoice",
		Text: &text, To: []string{"customer@example.com"},
		Tags: map[string]string{"invico_delivery": "delivery-key-123", "kind": "invoice"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkEmailSent(ctx, email.ID, "ses", "ses-1", "250 ok"); err != nil {
		t.Fatal(err)
	}
	svc := NewService(st, slog.New(slog.NewTextHandler(io.Discard, nil)), 3, secret.Key{}, "")
	if err := svc.Apply(ctx, Event{
		Kind: "delivered", Recipient: "customer@example.com", EmailID: email.ID,
		Detail: "The provider confirmed delivery",
	}); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	if err := pool.QueryRow(ctx, `SELECT data FROM events
		WHERE project_id = $1 AND subject_id = $2 AND type = 'email.delivered'`, project.ID, email.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	tags, ok := data["tags"].(map[string]any)
	if !ok || tags["invico_delivery"] != "delivery-key-123" || tags["kind"] != "invoice" {
		t.Fatalf("delivery event tags = %#v (full data %#v)", data["tags"], data)
	}
}

func TestApplyFindsEmailByCustomMessageID(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	ctx := context.Background()
	project, _, _, err := st.CreateProject(ctx, "custom-mid", "Custom MID", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	text := "body"
	customMID := "<inv-2026-0042-ab12cd@invico.org>"
	email, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: project.ID, Sender: "billing@example.com", MessageID: customMID,
		Subject: "Invoice", Text: &text, To: []string{"customer@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if email.MessageID != customMID {
		t.Fatalf("stored message id = %q", email.MessageID)
	}
	if err := st.MarkEmailSent(ctx, email.ID, "ses", "ses-1", "250 ok"); err != nil {
		t.Fatal(err)
	}
	svc := NewService(st, slog.New(slog.NewTextHandler(io.Discard, nil)), 3, secret.Key{}, "")
	if err := svc.Apply(ctx, Event{
		Kind: "delivered", Recipient: "customer@example.com", MessageID: customMID,
		Detail: "The provider confirmed delivery",
	}); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM emails WHERE id = $1`, email.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "delivered" {
		t.Fatalf("status = %q, want delivered", status)
	}
}
