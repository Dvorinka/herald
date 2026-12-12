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

func TestSendGridProviderRowDelivers(t *testing.T) {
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

	var capturedAuth, capturedPath, capturedEmailArg string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedAuth = r.Header.Get("Authorization")
		capturedPath = r.URL.Path
		var body struct {
			Personalizations []struct {
				CustomArgs map[string]string `json:"custom_args"`
			} `json:"personalizations"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		if len(body.Personalizations) > 0 {
			capturedEmailArg = body.Personalizations[0].CustomArgs["herald_email_id"]
		}
		w.Header().Set("X-Message-Id", "sg-outbox-1")
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	plain, err := store.ProviderCredentials{APIKey: "sg-row-key"}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sealedCreds, err := secret.Seal(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	row, err := st.CreateProvider(ctx, store.Provider{
		ProjectID: projectID, Name: "sendgrid", Type: "sendgrid",
		Host: &srv.URL, CredentialsEncrypted: sealedCreds,
	})
	if err != nil {
		t.Fatal(err)
	}
	sgType := "sendgrid"
	// SendGrid manages DKIM itself, so the domain stores no herald key.
	if _, err := st.CreateDomain(ctx, projectID, "example.com", &sgType, &row.ID, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	text := "via sendgrid"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Per-domain sendgrid", Text: &text, To: []string{"to@example.net"},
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
	if capturedAuth != "Bearer sg-row-key" || capturedPath != "/v3/mail/send" || capturedEmailArg != e.ID {
		t.Fatalf("sendgrid fake auth=%q path=%q custom_arg=%q, want Bearer sg-row-key, /v3/mail/send, custom_arg=%s", capturedAuth, capturedPath, capturedEmailArg, e.ID)
	}
	got, err := st.GetEmail(ctx, projectID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sent" || got.Provider == nil || *got.Provider != "sendgrid" || got.ProviderMessageID == nil || *got.ProviderMessageID != "sg-outbox-1" {
		t.Fatalf("email after sendgrid send: status=%s provider=%v provider_message_id=%v", got.Status, got.Provider, got.ProviderMessageID)
	}
}
