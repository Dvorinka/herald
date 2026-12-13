package outbox

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestResendProviderRowDelivers(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	if _, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin}); err != nil {
		t.Fatal(err)
	}
	var projectID string
	if err := pool.QueryRow(ctx, `SELECT id FROM projects WHERE slug = 'acme'`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	key := secret.Key{}

	var capturedAuth, capturedPath string
	var capturedBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedAuth = r.Header.Get("Authorization")
		capturedPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &capturedBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"re_outbox1"}`)
	}))
	defer srv.Close()

	plain, err := store.ProviderCredentials{APIKey: "re-row-key"}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sealedCreds, err := secret.Seal(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	row, err := st.CreateProvider(ctx, store.Provider{
		ProjectID: projectID, Name: "resend", Type: "resend",
		Host: &srv.URL, CredentialsEncrypted: sealedCreds,
	})
	if err != nil {
		t.Fatal(err)
	}
	rsType := "resend"
	// Resend manages DKIM itself, so the domain stores no herald key.
	if _, err := st.CreateDomain(ctx, projectID, "example.com", &rsType, &row.ID, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	text := "via resend"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Per-domain resend", Text: &text, To: []string{"to@example.net"},
	})
	if err != nil {
		t.Fatal(err)
	}
	dead, err := provider.NewSMTP("smtp", provider.SMTPConfig{Host: "127.0.0.1", Port: 9, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	processed, err := NewWorker(st, dead, slog.New(slog.NewTextHandler(io.Discard, nil)), key, "", "").ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	if capturedAuth != "Bearer re-row-key" || capturedPath != "/emails" {
		t.Fatalf("resend fake auth=%q path=%q, want Bearer re-row-key, /emails", capturedAuth, capturedPath)
	}
	tags, _ := capturedBody["tags"].([]any)
	if len(tags) != 1 {
		t.Fatalf("resend fake tags=%v, want one herald_email_id tag", tags)
	}
	tag, _ := tags[0].(map[string]any)
	if tag["name"] != "herald_email_id" || tag["value"] != e.ID {
		t.Fatalf("resend fake tag=%v, want herald_email_id=%s", tag, e.ID)
	}
	got, err := st.GetEmail(ctx, projectID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sent" || got.Provider == nil || *got.Provider != "resend" || got.ProviderMessageID == nil || *got.ProviderMessageID != "re_outbox1" {
		t.Fatalf("email after resend send: status=%s provider=%v provider_message_id=%v", got.Status, got.Provider, got.ProviderMessageID)
	}
}
