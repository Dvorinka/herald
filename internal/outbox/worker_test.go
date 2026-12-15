package outbox

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/bounce"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type smtpSink struct {
	host            string
	port            int
	raw             chan string
	mail            chan string
	rcpt            chan string
	rejectData      string
	rejectRecipient string
	// onDataReject, when set, runs in the sink goroutine after DATA is
	// received and before the rejectData response is written, so a test
	// can change the world (e.g. insert a suppression) deterministically
	// between the provider's transient error and the next attempt. It is
	// a shared pointer because the serving goroutine captured its own
	// copy of this struct at construction.
	onDataReject *sinkDataHook
}

// sinkDataHook is the mutex-guarded callback above: tests arm it after
// the sink is already serving, and the sink goroutine reads it per DATA.
type sinkDataHook struct {
	mu sync.Mutex
	fn func()
}

func (h *sinkDataHook) set(fn func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fn = fn
}

func (h *sinkDataHook) run() {
	h.mu.Lock()
	fn := h.fn
	h.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func startSMTPSink(t *testing.T) smtpSink {
	return startSMTPSinkWithOptions(t, "", "")
}

func startSMTPSinkWithReject(t *testing.T, rejectData bool) smtpSink {
	if !rejectData {
		return startSMTPSink(t)
	}
	return startSMTPSinkWithOptions(t, "451 4.3.0 temporary failure", "")
}

func startSMTPSinkWithDataResponse(t *testing.T, rejectData string) smtpSink {
	return startSMTPSinkWithOptions(t, rejectData, "")
}

func startSMTPSinkWithRecipientReject(t *testing.T, recipient string) smtpSink {
	return startSMTPSinkWithOptions(t, "", recipient)
}

func startSMTPSinkWithOptions(t *testing.T, rejectData, rejectRecipient string) smtpSink {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	s := smtpSink{raw: make(chan string, 1), mail: make(chan string, 20), rcpt: make(chan string, 20), rejectData: rejectData, rejectRecipient: rejectRecipient, onDataReject: &sinkDataHook{}}
	fmt.Sscanf(ln.Addr().String(), "127.0.0.1:%d", &s.port)
	s.host = "127.0.0.1"
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				r := bufio.NewReader(conn)
				write := func(format string, args ...any) { _, _ = fmt.Fprintf(conn, format+"\r\n", args...) }
				write("220 sink.test ESMTP")
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					upper := strings.ToUpper(strings.TrimSpace(line))
					switch {
					case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
						write("250-sink.test\r\n250 OK")
					case strings.HasPrefix(upper, "AUTH"):
						write("235 OK")
					case strings.HasPrefix(upper, "MAIL FROM:"):
						s.mail <- line
						write("250 OK")
					case strings.HasPrefix(upper, "RCPT TO:"):
						s.rcpt <- line
						if s.rejectRecipient != "" && strings.Contains(upper, "<"+strings.ToUpper(s.rejectRecipient)+">") {
							write("550 5.1.1 user unknown")
						} else {
							write("250 OK")
						}
					case upper == "DATA":
						if s.rejectData != "" {
							if s.onDataReject != nil {
								s.onDataReject.run()
							}
							write("%s", s.rejectData)
							continue
						}
						write("354 End data with <CR><LF>.<CR><LF>")
						var b strings.Builder
						for {
							l, err := r.ReadString('\n')
							if err != nil {
								return
							}
							if l == ".\r\n" {
								break
							}
							b.WriteString(l)
						}
						s.raw <- b.String()
						write("250 2.0.0 Ok: queued as sink-message-1")
					case upper == "QUIT":
						write("221 Bye")
						return
					default:
						write("502 unsupported")
					}
				}
			}(conn)
		}
	}()
	return s
}

func TestSendThroughRealSMTPListener(t *testing.T) {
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
	text := "hello over smtp"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "Sender <sender@example.com>", Subject: "Sink test",
		Text: &text, To: []string{"to@example.com"}, BCC: []string{"hidden@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sink := startSMTPSink(t)
	p, err := provider.NewSMTP("smtp", provider.SMTPConfig{Host: sink.host, Port: sink.port, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(st, p, slog.New(slog.NewTextHandler(io.Discard, nil)), secret.Key{}, "", "")
	processed, err := w.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	select {
	case raw := <-sink.raw:
		if !strings.Contains(raw, "Subject: Sink test") || !strings.Contains(raw, "To: to@example.com") {
			t.Fatalf("raw message missing headers:\n%s", raw)
		}
		if strings.Contains(raw, "hidden@example.com") {
			t.Fatalf("bcc leaked into headers:\n%s", raw)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("smtp sink received no message")
	}
	got, err := st.GetEmail(ctx, projectID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sent" || got.ProviderMessageID == nil || !strings.Contains(*got.ProviderMessageID, "sink-message-1") {
		t.Fatalf("email after send: status=%s provider id=%v", got.Status, got.ProviderMessageID)
	}
	var sent, attempted, queued, suppressionChecked int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.sent'`, e.ID).Scan(&sent); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.attempted' AND data->>'provider' = 'smtp'`, e.ID).Scan(&attempted); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.queued'`, e.ID).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.suppression_checked' AND data->>'provider' = 'smtp'`, e.ID).Scan(&suppressionChecked); err != nil {
		t.Fatal(err)
	}
	if sent != 1 || attempted != 1 || queued != 1 || suppressionChecked != 1 {
		t.Fatalf("events sent=%d attempted=%d queued=%d suppression_checked=%d, want 1/1/1/1", sent, attempted, queued, suppressionChecked)
	}
}

func TestSingleRecipientHandoffUsesRecipientBoundBounceSender(t *testing.T) {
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
	text := "hello over smtp"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Bounce binding", Text: &text, To: []string{"customer@example.com"},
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
	want := "MAIL FROM:<" + bounce.Address(key, projectID, e.ID, "customer@example.com", "bounces.example.com") + ">"
	select {
	case mailFrom := <-sink.mail:
		if !strings.HasPrefix(strings.TrimSpace(mailFrom), want) {
			t.Fatalf("MAIL FROM = %q, want prefix %q", mailFrom, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("smtp sink received no MAIL FROM")
	}
}

func TestMultiRecipientHandoffDoesNotUseUnboundBounceSender(t *testing.T) {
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
	text := "hello over smtp"
	_, _, err = st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Bounce binding", Text: &text, To: []string{"one@example.com", "two@example.com"},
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
	select {
	case mailFrom := <-sink.mail:
		if !strings.HasPrefix(strings.TrimSpace(mailFrom), "MAIL FROM:<sender@example.com>") {
			t.Fatalf("multi-recipient MAIL FROM = %q, want ordinary sender", mailFrom)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("smtp sink received no MAIL FROM")
	}
}

func TestTransientRetriesFollowScheduleThenFail(t *testing.T) {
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
	text := "retry me"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Retry", Text: &text, To: []string{"to@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sink := startSMTPSinkWithReject(t, true)
	p, err := provider.NewSMTP("smtp", provider.SMTPConfig{Host: sink.host, Port: sink.port, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(st, p, slog.New(slog.NewTextHandler(io.Discard, nil)), secret.Key{}, "", "")

	delays := []float64{30, 120, 600, 1800, 7200, 21600}
	for attempt := 1; attempt <= len(delays)+1; attempt++ {
		if attempt > 1 {
			if _, err := pool.Exec(ctx, `UPDATE emails SET next_attempt_at = now() - interval '1 second' WHERE id = $1`, e.ID); err != nil {
				t.Fatal(err)
			}
		}
		processed, err := w.ProcessOnce(ctx)
		if err != nil || !processed {
			t.Fatalf("attempt %d ProcessOnce processed=%v err=%v", attempt, processed, err)
		}
		got, err := st.GetEmail(ctx, projectID, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		if attempt <= len(delays) {
			if got.Status != "queued" {
				t.Fatalf("attempt %d status=%s, want queued", attempt, got.Status)
			}
			var delay float64
			if err := pool.QueryRow(ctx, `SELECT extract(epoch from next_attempt_at - updated_at) FROM emails WHERE id = $1`, e.ID).Scan(&delay); err != nil {
				t.Fatal(err)
			}
			if math.Abs(delay-delays[attempt-1]) > 2 {
				t.Fatalf("attempt %d retry delay %.3fs, want %.0fs", attempt, delay, delays[attempt-1])
			}
			continue
		}
		if got.Status != "failed" {
			t.Fatalf("final attempt status=%s, want failed", got.Status)
		}
	}

	var queued, attempted, delayed, failed, providerEvents, suppressionChecked int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.queued'`, e.ID).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.attempted' AND data->>'provider' = 'smtp'`, e.ID).Scan(&attempted); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.delayed'`, e.ID).Scan(&delayed); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.failed'`, e.ID).Scan(&failed); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type IN ('email.queued', 'email.failed') AND data->>'provider' = 'smtp'`, e.ID).Scan(&providerEvents); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.suppression_checked' AND data->>'provider' = 'smtp'`, e.ID).Scan(&suppressionChecked); err != nil {
		t.Fatal(err)
	}
	wantQueued := len(delays) + 1 // initial accept plus one requeue per transient attempt
	wantAttempts := len(delays) + 1
	if queued != wantQueued || attempted != wantAttempts || delayed != 0 || failed != 1 || suppressionChecked != wantAttempts {
		t.Fatalf("events queued=%d attempted=%d delayed=%d failed=%d suppression_checked=%d, want %d/%d/0/1/%d", queued, attempted, delayed, failed, suppressionChecked, wantQueued, wantAttempts, wantAttempts)
	}
	if providerEvents != len(delays)+1 {
		t.Fatalf("provider-named retry/failure events=%d, want %d", providerEvents, len(delays)+1)
	}
}

func TestSuppressionIsEnforcedBeforeProviderHandoff(t *testing.T) {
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
	text := "do not send"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Suppressed", Text: &text, To: []string{"blocked@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	addr := "blocked@example.com"
	if _, err := st.CreateSuppression(ctx, projectID, "manual", &addr, nil, "test", nil); err != nil {
		t.Fatal(err)
	}
	// Port 9 is discard and normally closed. If the worker wrongly attempts a
	// handoff, the provider errors transiently and the row stays queued instead
	// of becoming suppressed.
	p, err := provider.NewSMTP("smtp", provider.SMTPConfig{Host: "127.0.0.1", Port: 9, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(st, p, slog.New(slog.NewTextHandler(io.Discard, nil)), secret.Key{}, "", "")
	processed, err := w.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	got, err := st.GetEmail(ctx, projectID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "suppressed" {
		t.Fatalf("status=%s, want suppressed", got.Status)
	}
	var recipientStatus string
	if err := pool.QueryRow(ctx, `SELECT status FROM email_recipients WHERE email_id = $1`, e.ID).Scan(&recipientStatus); err != nil {
		t.Fatal(err)
	}
	if recipientStatus != "suppressed" {
		t.Fatalf("recipient status=%s", recipientStatus)
	}
}

func TestProviderRejectionEventKeepsSMTPResponse(t *testing.T) {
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
	text := "rejected"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Reject", Text: &text, To: []string{"missing@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sink := startSMTPSinkWithDataResponse(t, "550 5.1.1 mailbox missing")
	p, err := provider.NewSMTP("smtp", provider.SMTPConfig{Host: sink.host, Port: sink.port, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(st, p, slog.New(slog.NewTextHandler(io.Discard, nil)), secret.Key{}, "", "")
	processed, err := w.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}

	var detail, response, providerName string
	err = pool.QueryRow(ctx, `SELECT data->>'detail', data->>'response', data->>'provider' FROM events WHERE subject_id = $1 AND type = 'email.failed'`, e.ID).Scan(&detail, &response, &providerName)
	if err != nil {
		t.Fatal(err)
	}
	if detail != "The provider rejected the message." || !strings.Contains(response, "smtp 550 5.1.1 mailbox missing") || providerName != "smtp" {
		t.Fatalf("failure event detail=%q response=%q provider=%q", detail, response, providerName)
	}
}

func TestPermanentRecipientRejectionCreatesBounceSuppression(t *testing.T) {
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
	text := "stop after a hard bounce"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Hard bounce", Text: &text, To: []string{"bad@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sink := startSMTPSinkWithRecipientReject(t, "bad@example.com")
	p, err := provider.NewSMTP("smtp", provider.SMTPConfig{Host: sink.host, Port: sink.port, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(st, p, slog.New(slog.NewTextHandler(io.Discard, nil)), secret.Key{}, "", "")
	processed, err := w.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	got, err := st.GetEmail(ctx, projectID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "failed" {
		t.Fatalf("status=%s, want failed", got.Status)
	}

	var typ, address, reason, notes string
	if err := pool.QueryRow(ctx, `
		SELECT type, address, reason, coalesce(notes, '') FROM suppressions
		WHERE project_id = $1 AND lower(address) = 'bad@example.com'`, projectID,
	).Scan(&typ, &address, &reason, &notes); err != nil {
		t.Fatal(err)
	}
	if typ != "bounce" || address != "bad@example.com" || !strings.Contains(reason, "Hard bounce") || notes != "smtp 550 5.1.1 permanent recipient rejection" {
		t.Fatalf("suppression type=%q address=%q reason=%q notes=%q", typ, address, reason, notes)
	}

	next, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Blocked retry", Text: &text, To: []string{"bad@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	processed, err = w.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("second ProcessOnce processed=%v err=%v", processed, err)
	}
	got, err = st.GetEmail(ctx, projectID, next.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "suppressed" {
		t.Fatalf("second status=%s, want suppressed", got.Status)
	}
}

func TestBounceSuppressionFailureStillFailsEmail(t *testing.T) {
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
	text := "fail even when suppression storage fails"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Hard bounce", Text: &text, To: []string{"bad@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		CREATE FUNCTION reject_suppression_insert() RETURNS trigger AS $$
		BEGIN
			RAISE EXCEPTION 'suppression storage unavailable';
		END;
		$$ LANGUAGE plpgsql`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		CREATE TRIGGER reject_suppression_insert BEFORE INSERT ON suppressions
		FOR EACH ROW EXECUTE FUNCTION reject_suppression_insert()`); err != nil {
		t.Fatal(err)
	}

	sink := startSMTPSinkWithRecipientReject(t, "bad@example.com")
	p, err := provider.NewSMTP("smtp", provider.SMTPConfig{Host: sink.host, Port: sink.port, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(st, p, slog.New(slog.NewTextHandler(io.Discard, nil)), secret.Key{}, "", "")
	processed, err := w.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	got, err := st.GetEmail(ctx, projectID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "failed" {
		t.Fatalf("status=%s, want failed", got.Status)
	}
}

func TestDomainPrivateKeySignsDKIM(t *testing.T) {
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
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	sealed, err := secret.Seal(secret.Key{}, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	publicKey := base64.StdEncoding.EncodeToString(pubDER)
	if _, err := st.CreateDomain(ctx, projectID, "example.com", nil, nil, nil, sealed, &publicKey); err != nil {
		t.Fatal(err)
	}
	text := "signed"
	if _, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Signed", Text: &text, To: []string{"to@example.net"},
	}); err != nil {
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
	select {
	case raw := <-sink.raw:
		if !strings.HasPrefix(raw, "DKIM-Signature:") || !strings.Contains(raw, "d=example.com") || !strings.Contains(raw, "s=herald") {
			t.Fatalf("missing expected DKIM signature:\n%s", raw)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("smtp sink received no message")
	}
}

func TestSESProviderDoesNotSignWithLegacyHeraldKey(t *testing.T) {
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
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	sealed, err := secret.Seal(secret.Key{}, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	publicKey := base64.StdEncoding.EncodeToString(pubDER)
	// Rows created before provider-aware DKIM may have key material even when
	// their provider is SES. The effective provider, not the row's history,
	// decides whether herald signs.
	sesProvider := "ses"
	if _, err := st.CreateDomain(ctx, projectID, "example.com", &sesProvider, nil, nil, sealed, &publicKey); err != nil {
		t.Fatal(err)
	}
	text := "ses signs"
	if _, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "SES", Text: &text, To: []string{"to@example.net"},
	}); err != nil {
		t.Fatal(err)
	}
	sink := startSMTPSink(t)
	p, err := provider.NewSMTP("ses", provider.SMTPConfig{Host: sink.host, Port: sink.port, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	processed, err := NewWorker(st, p, slog.New(slog.NewTextHandler(io.Discard, nil)), secret.Key{}, "", "").ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	select {
	case raw := <-sink.raw:
		if strings.Contains(raw, "DKIM-Signature:") {
			t.Fatalf("ses handoff carries a herald DKIM signature:\n%s", raw)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("smtp sink received no message")
	}
}
