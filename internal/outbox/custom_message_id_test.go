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

func TestSESHandoffPreservesCustomMessageID(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	p, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	sesProvider := "ses"
	if _, err := st.CreateDomain(ctx, p.ID, "example.com", &sesProvider, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	custom := "<inv-ses-custom-1@mail.invico.org>"
	text := "ses custom message id"
	e, dup, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: p.ID, Sender: "billing@example.com", MessageID: custom,
		Subject: "Custom Message-ID", Text: &text, To: []string{"to@example.net"},
	})
	if err != nil || dup {
		t.Fatalf("create email: dup=%v err=%v", dup, err)
	}
	sink := startSMTPSink(t)
	ses, err := provider.NewSMTP("ses", provider.SMTPConfig{Host: sink.host, Port: sink.port, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	processed, err := NewWorker(st, ses, slog.New(slog.NewTextHandler(io.Discard, nil)), secret.Key{}, "", "").ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	select {
	case raw := <-sink.raw:
		if !strings.Contains(raw, "Message-ID: "+custom+"\r\n") {
			t.Fatalf("SES handoff missing custom Message-ID %q:\n%s", custom, raw)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("smtp sink received no message")
	}
	got, err := st.GetEmail(ctx, p.ID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sent" || got.MessageID != custom {
		t.Fatalf("stored email status=%q message_id=%q, want sent and %q", got.Status, got.MessageID, custom)
	}
	var sentMessageID string
	if err := pool.QueryRow(ctx, `SELECT data->>'message_id' FROM events WHERE subject_id = $1 AND type = 'email.sent'`, e.ID).Scan(&sentMessageID); err != nil {
		t.Fatal(err)
	}
	if sentMessageID != custom {
		t.Fatalf("email.sent event message_id = %q, want %q", sentMessageID, custom)
	}
}
