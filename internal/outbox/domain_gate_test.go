package outbox

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// Mail queued before the operator turned sending off for its domain fails
// permanently at handoff; the provider is never called.
func TestSendingDisabledDomainFailsAtHandoff(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	_, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	var projectID string
	if err := pool.QueryRow(ctx, `SELECT id FROM projects WHERE slug = 'acme'`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	key := secret.Key{}
	sink := startSMTPSink(t)
	sealedDKIM, publicKey := sealedTestDKIM(t, key)
	smtpType := "smtp"
	dom, err := st.CreateDomain(ctx, projectID, "example.com", &smtpType, nil, nil, sealedDKIM, &publicKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateDomainFlags(ctx, projectID, dom.ID, false, true, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	text := "queued before the flip"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Disabled domain", Text: &text, To: []string{"to@example.net"},
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err := provider.NewSMTP("smtp", provider.SMTPConfig{Host: sink.host, Port: sink.port, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	processed, err := NewWorker(st, p, slog.New(slog.NewTextHandler(io.Discard, nil)), key, "", "").ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	got, err := st.GetEmail(ctx, projectID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "failed" {
		t.Fatalf("email status=%s, want failed (permanent, not retry)", got.Status)
	}
	var detail string
	if err := pool.QueryRow(ctx, `SELECT data->>'detail' FROM events WHERE subject_id = $1 AND type = 'email.failed'`, e.ID).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, "Sending is disabled for the domain example.com") {
		t.Fatalf("failure detail=%q", detail)
	}
	select {
	case raw := <-sink.raw:
		t.Fatalf("provider was called for a sending-disabled domain:\n%s", raw)
	case <-time.After(300 * time.Millisecond):
	}
}
