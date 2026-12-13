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

func TestScalewayProviderRowDelivers(t *testing.T) {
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
		capturedKey = r.Header.Get("X-Auth-Token")
		capturedPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &capturedBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"emails":[{"id":"scw-outbox-1","message_id":"scw-msg-1"}]}`)
	}))
	defer srv.Close()

	plain, err := store.ProviderCredentials{APIKey: "scw-row-key", ProjectID: "proj-1"}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sealedCreds, err := secret.Seal(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	row, err := st.CreateProvider(ctx, store.Provider{
		ProjectID: projectID, Name: "scaleway", Type: "scaleway",
		Host: &srv.URL, CredentialsEncrypted: sealedCreds,
	})
	if err != nil {
		t.Fatal(err)
	}
	brType := "scaleway"
	// Scaleway manages DKIM itself, so the domain stores no herald key.
	if _, err := st.CreateDomain(ctx, projectID, "example.com", &brType, &row.ID, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	text := "via scaleway"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Per-domain scaleway", Text: &text, To: []string{"to@example.net"},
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
	if capturedKey != "scw-row-key" || capturedPath != "/regions/fr-par/emails" {
		t.Fatalf("scaleway fake token=%q path=%q, want scw-row-key, /regions/fr-par/emails", capturedKey, capturedPath)
	}
	if capturedBody["project_id"] != "proj-1" {
		t.Fatalf("scaleway fake project_id=%v", capturedBody["project_id"])
	}
	foundCorr := false
	for _, h := range capturedBody["additional_headers"].([]any) {
		m := h.(map[string]any)
		if m["key"] == "X-Herald-Email-Id" && m["value"] == e.ID {
			foundCorr = true
		}
	}
	if !foundCorr {
		t.Fatalf("scaleway fake headers=%v, want X-Herald-Email-Id=%s", capturedBody["additional_headers"], e.ID)
	}
	got, err := st.GetEmail(ctx, projectID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sent" || got.Provider == nil || *got.Provider != "scaleway" || got.ProviderMessageID == nil || *got.ProviderMessageID != "scw-msg-1" {
		t.Fatalf("email after scaleway send: status=%s provider=%v provider_message_id=%v", got.Status, got.Provider, got.ProviderMessageID)
	}
}
