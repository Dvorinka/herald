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

func TestPartialSuppressionIsEnforcedBeforeProviderHandoff(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	project, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	text := "partial suppression"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: project.ID, Sender: "sender@example.com", Subject: "Partial suppression", Text: &text,
		To:  []string{"good@example.com", "blocked@example.com"},
		CC:  []string{"copy@blocked.test"},
		BCC: []string{"hidden@example.com", "hidden@blocked.test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	address := "blocked@example.com"
	if _, err := st.CreateSuppression(ctx, project.ID, "manual", &address, nil, "manual block", nil); err != nil {
		t.Fatal(err)
	}
	domain := "blocked.test"
	if _, err := st.CreateSuppression(ctx, project.ID, "manual", nil, &domain, "domain block", nil); err != nil {
		t.Fatal(err)
	}

	sink := startSMTPSink(t)
	p, err := provider.NewSMTP("smtp", provider.SMTPConfig{Host: sink.host, Port: sink.port, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	processed, err := NewWorker(st, p, slog.New(slog.NewTextHandler(io.Discard, nil)), secret.Key{}, "", "").ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}

	var raw string
	select {
	case raw = <-sink.raw:
	case <-time.After(3 * time.Second):
		t.Fatal("smtp sink received no message")
	}

	var rcpts []string
drain:
	for {
		select {
		case line := <-sink.rcpt:
			rcpts = append(rcpts, line)
		default:
			break drain
		}
	}
	envelope := strings.Join(rcpts, "\n")
	for _, unwanted := range []string{"RCPT TO:<blocked@example.com>", "RCPT TO:<copy@blocked.test>", "RCPT TO:<hidden@blocked.test>"} {
		if strings.Contains(envelope, unwanted) {
			t.Fatalf("suppressed recipient reached provider envelope %q; rcpts:\n%s", unwanted, envelope)
		}
	}
	for _, want := range []string{"RCPT TO:<good@example.com>", "RCPT TO:<hidden@example.com>"} {
		if !strings.Contains(envelope, want) {
			t.Fatalf("provider envelope lacks %s; rcpts:\n%s", want, envelope)
		}
	}
	if strings.Count(envelope, "RCPT TO:<") != 2 {
		t.Fatalf("provider envelope rcpt count in:\n%s", envelope)
	}

	if strings.Contains(raw, "blocked@example.com") || strings.Contains(raw, "copy@blocked.test") || strings.Contains(raw, "hidden@blocked.test") {
		t.Fatalf("suppressed recipient leaked into message headers:\n%s", raw)
	}

	var events int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.suppressed'`, e.ID).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events != 3 {
		t.Fatalf("email.suppressed events=%d, want 3", events)
	}
	got, err := st.GetEmail(ctx, project.ID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sent" {
		t.Fatalf("status=%s, want sent after partial suppression", got.Status)
	}
}
