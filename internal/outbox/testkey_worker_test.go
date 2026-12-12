package outbox

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// A test-mode key's email is accepted (status sent) with no provider handoff:
// the SMTP provider points at a closed port, so any handoff attempt would
// leave the row queued/retrying instead.
func TestTestModeEmailNeverHandedToProvider(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	proj, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_ = proj
	var projectID string
	if err := pool.QueryRow(ctx, `SELECT id FROM projects WHERE slug = 'acme'`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	key, _, err := st.CreateTestAPIKey(ctx, projectID, "sandbox", []apikey.Scope{apikey.Send})
	if err != nil {
		t.Fatal(err)
	}
	if !key.Test {
		t.Fatal("created key not marked test")
	}
	text := "sandbox only"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Sandbox", Text: &text,
		To: []string{"someone@example.com"}, APIKeyID: key.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err := provider.NewSMTP("smtp", provider.SMTPConfig{Host: "127.0.0.1", Port: 9, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(st, p, slog.New(slog.NewTextHandler(io.Discard, nil)), secret.Key{})
	processed, err := w.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	got, err := st.GetEmail(ctx, projectID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sent" {
		t.Fatalf("status=%s, want sent (test-accepted)", got.Status)
	}
	if got.Provider != nil {
		t.Fatalf("provider=%s, want nil for test-mode", *got.Provider)
	}
}
