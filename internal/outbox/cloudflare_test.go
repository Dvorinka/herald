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

func TestCloudflareProviderRowDelivers(t *testing.T) {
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

	var capturedPath, capturedAuth string
	var capturedBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedAuth = r.Header.Get("Authorization")
		capturedPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &capturedBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"success":true,"errors":[],"result":{"message_id":"cf-outbox-1","delivered":["to@example.net"],"permanent_bounces":[],"queued":[],"suppressed_recipients":[]}}`)
	}))
	defer srv.Close()

	plain, err := store.ProviderCredentials{APIToken: "cf-row-token", AccountID: "acct999"}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sealedCreds, err := secret.Seal(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	row, err := st.CreateProvider(ctx, store.Provider{
		ProjectID: projectID, Name: "cloudflare", Type: "cloudflare",
		Host: &srv.URL, CredentialsEncrypted: sealedCreds,
	})
	if err != nil {
		t.Fatal(err)
	}
	cfType := "cloudflare"
	// Cloudflare manages DKIM itself, so the domain stores no herald key.
	if _, err := st.CreateDomain(ctx, projectID, "example.com", &cfType, &row.ID, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	text := "via cloudflare"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Per-domain cloudflare", Text: &text, To: []string{"to@example.net"},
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
	if capturedAuth != "Bearer cf-row-token" || capturedPath != "/accounts/acct999/email/sending/send" {
		t.Fatalf("cloudflare fake auth=%q path=%q, want Bearer cf-row-token, /accounts/acct999/email/sending/send", capturedAuth, capturedPath)
	}
	headers, _ := capturedBody["headers"].(map[string]any)
	if headers["X-Herald-Email-Id"] != e.ID {
		t.Fatalf("cloudflare fake X-Herald-Email-Id=%v, want [%s]", headers["X-Herald-Email-Id"], e.ID)
	}
	got, err := st.GetEmail(ctx, projectID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sent" || got.Provider == nil || *got.Provider != "cloudflare" || got.ProviderMessageID == nil || *got.ProviderMessageID != "cf-outbox-1" {
		t.Fatalf("email after cloudflare send: status=%s provider=%v provider_message_id=%v", got.Status, got.Provider, got.ProviderMessageID)
	}
}
