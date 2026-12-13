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

func TestSESv2ProviderRowDelivers(t *testing.T) {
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

	var capturedKey, capturedPath string
	var capturedBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedKey = r.Header.Get("Authorization")
		capturedPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &capturedBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"MessageId":"01000190-sesv2-outbox-1"}`)
	}))
	defer srv.Close()

	plain, err := store.ProviderCredentials{AccessKeyID: "AKIDROW", SecretAccessKey: "row-secret"}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sealedCreds, err := secret.Seal(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	region, host := "eu-west-1", srv.URL
	row, err := st.CreateProvider(ctx, store.Provider{
		ProjectID: projectID, Name: "sesv2", Type: "sesv2", Region: &region,
		Host: &host, CredentialsEncrypted: sealedCreds,
	})
	if err != nil {
		t.Fatal(err)
	}
	brType := "sesv2"
	// SESv2 manages DKIM itself, so the domain stores no herald key.
	if _, err := st.CreateDomain(ctx, projectID, "example.com", &brType, &row.ID, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	text := "via sesv2"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Per-domain sesv2", Text: &text, To: []string{"to@example.net"},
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
	if capturedPath != "/v2/email/outbound-emails" || len(capturedKey) < 13 || capturedKey[:13] != "AWS4-HMAC-SHA" {
		t.Fatalf("sesv2 fake auth=%q path=%q", capturedKey, capturedPath)
	}
	tags, _ := capturedBody["EmailTags"].([]any)
	if len(tags) != 1 {
		t.Fatalf("sesv2 fake tags=%v, want one herald-email-id tag", tags)
	}
	tag, _ := tags[0].(map[string]any)
	if tag["Name"] != "herald-email-id" || tag["Value"] != e.ID {
		t.Fatalf("sesv2 fake tag=%v, want herald-email-id=%s", tag, e.ID)
	}
	got, err := st.GetEmail(ctx, projectID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sent" || got.Provider == nil || *got.Provider != "sesv2" || got.ProviderMessageID == nil || *got.ProviderMessageID != "01000190-sesv2-outbox-1" {
		t.Fatalf("email after brevo send: status=%s provider=%v provider_message_id=%v", got.Status, got.Provider, got.ProviderMessageID)
	}
}
