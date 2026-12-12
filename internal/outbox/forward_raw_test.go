package outbox

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/bounce"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// TestForwardedRawCopySendsVerbatimWithRewrittenEnvelope is the outbox
// half of a forward routing rule: the stored raw MIME goes to the
// provider byte for byte (original headers, DKIM-bearing body and the
// trace header intact), the envelope recipient is the forward target,
// and the envelope sender is the recipient-bound return path on the
// bounce domain — the SPF-aligned rewrite herald applies to every
// single-recipient handoff — never the original sender.
func TestForwardedRawCopySendsVerbatimWithRewrittenEnvelope(t *testing.T) {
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
	raw := []byte("X-Herald-Forwarded-From: in_original\r\n" +
		"From: Alice Liddell <alice@other.example>\r\n" +
		"To: in@example.com\r\nSubject: Forward me\r\nMessage-ID: <orig@other.example>\r\n\r\n" +
		"original body\r\n")
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "Alice Liddell <alice@other.example>", Subject: "Forward me",
		Headers: map[string]string{"X-Herald-Forwarded-From": "in_original"},
		To:      []string{"dest@elsewhere.example"}, RawMIME: raw,
	})
	if err != nil {
		t.Fatal(err)
	}
	sink := startSMTPSink(t)
	p, err := provider.NewSMTP("smtp", provider.SMTPConfig{Host: sink.host, Port: sink.port, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	key := secret.Key{7}
	w := NewWorker(st, p, slog.New(slog.NewTextHandler(io.Discard, nil)), key, "bounces.example.com", "")
	if processed, err := w.ProcessOnce(ctx); err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	wantFrom := "MAIL FROM:<" + bounce.Address(key, projectID, e.ID, "dest@elsewhere.example", "bounces.example.com") + ">"
	select {
	case mailFrom := <-sink.mail:
		if !strings.HasPrefix(strings.TrimSpace(mailFrom), wantFrom) {
			t.Fatalf("MAIL FROM = %q, want prefix %q (rewritten envelope, not the original sender)", mailFrom, wantFrom)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("smtp sink received no MAIL FROM")
	}
	select {
	case rcpt := <-sink.rcpt:
		if !strings.Contains(strings.ToUpper(rcpt), "<DEST@ELSEWHERE.EXAMPLE>") {
			t.Fatalf("RCPT TO = %q, want the forward target", rcpt)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("smtp sink received no RCPT TO")
	}
	select {
	case data := <-sink.raw:
		for _, want := range []string{
			"X-Herald-Forwarded-From: in_original",
			"From: Alice Liddell <alice@other.example>",
			"To: in@example.com",
			"Subject: Forward me",
			"Message-ID: <orig@other.example>",
			"original body",
		} {
			if !strings.Contains(data, want) {
				t.Fatalf("forwarded data missing %q:\n%s", want, data)
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatal("smtp sink received no DATA")
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM emails WHERE id = $1`, e.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "sent" {
		t.Fatalf("forwarded email status = %s, want sent", status)
	}
}
