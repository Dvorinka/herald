package feedback

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/bounce"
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
		Tags: map[string]string{"delivery_id": "delivery-key-123", "kind": "invoice"},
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
	if !ok || tags["delivery_id"] != "delivery-key-123" || tags["kind"] != "invoice" {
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
	customMID := "<inv-2026-0042-ab12cd@example.org>"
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

func TestApplySESv2AndCrossTenantMessageIDIsolation(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	ctx := context.Background()
	pA, _, _, err := st.CreateProject(ctx, "tenant-a", "Tenant A", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	pB, _, _, err := st.CreateProject(ctx, "tenant-b", "Tenant B", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	text := "body"
	sharedMID := "<shared-inv-001@example.org>"
	eA, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: pA.ID, Sender: "a@example.com", MessageID: sharedMID,
		Subject: "A", Text: &text, To: []string{"alice@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	eB, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: pB.ID, Sender: "b@example.com", MessageID: sharedMID,
		Subject: "B", Text: &text, To: []string{"bob@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkEmailSent(ctx, eA.ID, "sesv2", "sesv2-msg-1", "250 ok"); err != nil {
		t.Fatal(err)
	}
	svc := NewService(st, slog.New(slog.NewTextHandler(io.Discard, nil)), 3, secret.Key{}, "")
	// Provider "ses" feedback correlates "sesv2" row without needing tags.
	if err := svc.Apply(ctx, Event{
		Kind: "delivered", Recipient: "alice@example.com", Provider: "ses", ProviderMessageID: "sesv2-msg-1",
	}); err != nil {
		t.Fatal(err)
	}
	// Shared custom Message-ID resolves to eA when recipient is alice, never eB.
	if err := svc.Apply(ctx, Event{
		Kind: "bounced", Class: ClassHard, Recipient: "alice@example.com", MessageID: sharedMID,
	}); err != nil {
		t.Fatal(err)
	}
	var statusA, statusB string
	_ = pool.QueryRow(ctx, `SELECT status FROM emails WHERE id = $1`, eA.ID).Scan(&statusA)
	_ = pool.QueryRow(ctx, `SELECT status FROM emails WHERE id = $1`, eB.ID).Scan(&statusB)
	if statusA != "bounced" {
		t.Fatalf("tenant A status = %q, want bounced", statusA)
	}
	if statusB != "queued" {
		t.Fatalf("tenant B status = %q, want queued (cross-tenant hijacked!)", statusB)
	}
	if _, err := pool.Exec(ctx, `UPDATE email_recipients SET address='alice@example.com' WHERE email_id=$1`, eB.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.EmailByMessageIDForRecipient(ctx, "", sharedMID, "alice@example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ambiguous feedback must be ignored, got %v", err)
	}
	if err := svc.Apply(ctx, Event{Provider: "ses", EmailID: eB.ID, Recipient: "stranger@example.com", Kind: "bounced", Class: ClassHard}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM suppressions WHERE project_id=$1`, pB.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unrelated recipient suppressed: count=%d err=%v", count, err)
	}
}

func TestParseSESNotificationTypeDelayAndHeadersFallback(t *testing.T) {
	raw := `{"notificationType":"DeliveryDelay","mail":{"messageId":"m-1","headers":[{"name":"Message-ID","value":"<hdr-1@example.org>"}]},"deliveryDelay":{"timestamp":"2026-12-28T00:00:00Z","delayType":"MailboxFull","delayedRecipients":[{"emailAddress":"u@example.com","status":"4.2.2","diagnosticCode":"quota"}]}}`
	events, ok, err := parseSESEvent(raw)
	if err != nil || !ok || len(events) != 1 {
		t.Fatalf("parseSESEvent = %+v ok=%v err=%v", events, ok, err)
	}
	if events[0].Kind != "delayed" || events[0].MessageID != "<hdr-1@example.org>" || events[0].Recipient != "u@example.com" {
		t.Fatalf("event = %+v", events[0])
	}
}

func TestProcessDSNMatchesCustomMessageID(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	ctx := context.Background()
	key := secret.Key{9}
	proj, _, _, err := st.CreateProject(ctx, "dsn-custom", "DSN Custom", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	text := "hi"
	mid := "<inv-dsn-1@example.org>"
	other, _, _, err := st.CreateProject(ctx, "other-dsn", "Other", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CreateEmail(ctx, store.CreateEmailInput{ProjectID: other.ID, Sender: "s@example.com", MessageID: mid, Subject: "Inv", Text: &text, To: []string{"rcpt@example.com"}}); err != nil {
		t.Fatal(err)
	}
	em, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: proj.ID, Sender: "s@example.com", MessageID: mid,
		Subject: "Inv", Text: &text, To: []string{"rcpt@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkEmailSent(ctx, em.ID, "smtp", "p1", "250 ok"); err != nil {
		t.Fatal(err)
	}
	verp := bounce.Address(key, proj.ID, em.ID, "rcpt@example.com", "bounces.example.com")
	dsn := strings.Join([]string{
		"Content-Type: multipart/report; report-type=delivery-status; boundary=\"B\"",
		"",
		"--B",
		"Content-Type: message/delivery-status",
		"",
		"Final-Recipient: rfc822;rcpt@example.com",
		"Action: failed",
		"Status: 5.1.1",
		"Diagnostic-Code: smtp; 550 user unknown",
		"",
		"--B",
		"Content-Type: text/rfc822-headers",
		"",
		"Message-ID: " + mid,
		"",
		"--B--",
		"",
	}, "\r\n")
	svc := NewService(st, slog.New(slog.NewTextHandler(io.Discard, nil)), 3, key, "bounces.example.com")
	if err := svc.ProcessDSN(ctx, proj.ID, []string{verp}, []byte(dsn)); err != nil {
		t.Fatal(err)
	}
	var status string
	_ = pool.QueryRow(ctx, `SELECT status FROM emails WHERE id = $1`, em.ID).Scan(&status)
	if status != "bounced" {
		t.Fatalf("status = %q, want bounced", status)
	}
}
