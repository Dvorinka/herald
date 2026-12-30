package submission

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/smtp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func selfSigned(t *testing.T) *tls.Config {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.X509KeyPair(
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
	)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Config{Certificates: []tls.Certificate{cert}}
}

type fixture struct {
	addr     string
	project  string
	sendKey  string
	adminKey string
	st       *store.Store
	pool     *pgxpool.Pool
}

func start(t *testing.T) fixture {
	t.Helper()
	pool := testdb.New(t)
	st := store.New(pool)
	ctx := context.Background()
	proj, _, adminKey, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, sendKey, err := st.CreateAPIKey(ctx, proj.ID, "app", []apikey.Scope{apikey.Send}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	dom, err := st.CreateDomain(ctx, proj.ID, "example.com", nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkDomainChecked(ctx, dom.ID, "verified"); err != nil {
		t.Fatal(err)
	}
	pending, err := st.CreateDomain(ctx, proj.ID, "pending.example.com", nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = pending
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{Domain: "localhost", TLSConfig: selfSigned(t)})
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return fixture{addr: ln.Addr().String(), project: proj.ID, sendKey: sendKey, adminKey: adminKey, st: st, pool: pool}
}

func dial(t *testing.T, addr, password string) *smtp.Client {
	t.Helper()
	c, err := smtp.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Hello("localhost"); err != nil {
		t.Fatal(err)
	}
	if err := c.StartTLS(&tls.Config{InsecureSkipVerify: true}); err != nil {
		t.Fatal(err)
	}
	if password != "" {
		if err := c.Auth(smtp.PlainAuth("", "app", password, "127.0.0.1")); err != nil {
			t.Fatalf("auth: %v", err)
		}
	}
	return c
}

const message = "From: Alice <alice@example.com>\r\nTo: bob@example.net\r\nSubject: hi there\r\nMessage-ID: <sub-1@example.com>\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nhello bob\r\n"

func TestSubmissionSendsAndDedupes(t *testing.T) {
	f := start(t)
	ctx := context.Background()

	// Unauthenticated MAIL FROM is refused.
	c := dial(t, f.addr, "")
	if err := c.Mail("alice@example.com"); err == nil {
		t.Fatal("unauthenticated MAIL accepted")
	}
	c.Close()

	// An admin-scope key is refused: submission is send-only.
	c = dial(t, f.addr, "")
	if err := c.Auth(smtp.PlainAuth("", "app", f.adminKey, "127.0.0.1")); err == nil {
		t.Fatal("admin key accepted for submission")
	}
	c.Close()

	c = dial(t, f.addr, f.sendKey)
	// Unverified sender domain is refused.
	if err := c.Mail("alice@pending.example.com"); err == nil {
		t.Fatal("unverified sender domain accepted")
	}
	c.Reset()
	if err := c.Mail("alice@example.com"); err != nil {
		t.Fatalf("mail: %v", err)
	}
	if err := c.Rcpt("bob@example.net"); err != nil {
		t.Fatalf("rcpt: %v", err)
	}
	w, err := c.Data()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(message)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("data: %v", err)
	}
	c.Quit()

	_ = ctx
	var count int
	var id, subject, text string
	if err := emailRow(t, f, &count, &id, &subject, &text); err != nil {
		t.Fatal(err)
	}
	if count != 1 || subject != "hi there" || !strings.Contains(text, "hello bob") {
		t.Fatalf("row count=%d subject=%q text=%q", count, subject, text)
	}

	// Same Message-ID again: same email, no second row.
	c = dial(t, f.addr, f.sendKey)
	if err := c.Mail("alice@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := c.Rcpt("bob@example.net"); err != nil {
		t.Fatal(err)
	}
	w, _ = c.Data()
	w.Write([]byte(message))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	c.Quit()
	if err := emailRow(t, f, &count, &id, &subject, &text); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("duplicate Message-ID created a second email (count=%d)", count)
	}
}

func emailRow(t *testing.T, f fixture, count *int, id, subject, text *string) error {
	t.Helper()
	return f.pool.QueryRow(context.Background(),
		`SELECT count(*), coalesce(max(id),''), coalesce(max(subject),''), coalesce(max(text),'') FROM emails WHERE project_id = $1`,
		f.project).Scan(count, id, subject, text)
}

const messageWithAttachment = "From: Alice <alice@example.com>\r\nTo: bob@example.net\r\nSubject: with file\r\nMessage-ID: <sub-att-1@example.com>\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=\"bb\"\r\n\r\n--bb\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nsee attached\r\n--bb\r\nContent-Type: text/plain; name=\"note.txt\"\r\nContent-Disposition: attachment; filename=\"note.txt\"\r\nContent-Transfer-Encoding: base64\r\n\r\ncGxhaW4gYXR0YWNobWVudA==\r\n--bb--\r\n"

func TestSubmissionAttachmentIsStored(t *testing.T) {
	f := start(t)
	c := dial(t, f.addr, f.sendKey)
	if err := c.Mail("alice@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := c.Rcpt("bob@example.net"); err != nil {
		t.Fatal(err)
	}
	w, _ := c.Data()
	w.Write([]byte(messageWithAttachment))
	if err := w.Close(); err != nil {
		t.Fatalf("data: %v", err)
	}
	c.Quit()
	var count int
	var id, subject, text string
	if err := emailRow(t, f, &count, &id, &subject, &text); err != nil {
		t.Fatal(err)
	}
	var fn, ct string
	var content []byte
	if err := f.pool.QueryRow(context.Background(),
		`SELECT filename, content_type, content FROM email_attachments WHERE email_id = $1`, id).Scan(&fn, &ct, &content); err != nil {
		t.Fatal(err)
	}
	if fn != "note.txt" || ct != "text/plain" || string(content) != "plain attachment" {
		t.Fatalf("attachment fn=%q ct=%q content=%q", fn, ct, content)
	}
}

func TestParseMessageAttachmentLimits(t *testing.T) {
	many := "From: a@example.com\r\nTo: b@example.net\r\nSubject: s\r\nContent-Type: multipart/mixed; boundary=\"bb\"\r\n\r\n--bb\r\nContent-Type: text/plain\r\n\r\nbody\r\n"
	for range 11 {
		many += "--bb\r\nContent-Type: application/octet-stream\r\nContent-Disposition: attachment; filename=\"f.bin\"\r\n\r\nx\r\n"
	}
	many += "--bb--\r\n"
	if _, err := parseMessage([]byte(many)); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatalf("11 attachments err=%v", err)
	}
	// A filename with a path falls back to a generated bare name.
	unsafe := strings.Replace(messageWithAttachment, `filename="note.txt"`, `filename="../evil.txt"`, 1)
	p, err := parseMessage([]byte(unsafe))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.attachments) != 1 || p.attachments[0].Filename != "attachment-1" {
		t.Fatalf("unsafe filename attachments=%+v", p.attachments)
	}
}

func TestSubmissionTestKeyQueuesTestModeNeverLive(t *testing.T) {
	f := start(t)
	ctx := context.Background()
	key, testKey, err := f.st.CreateAPIKey(ctx, f.project, "sandbox", []apikey.Scope{apikey.Send}, apikey.Test)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(testKey, "hk_test_") {
		t.Fatalf("test key %q does not carry hk_test_ prefix", testKey)
	}
	c := dial(t, f.addr, testKey)
	if err := c.Mail("alice@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := c.Rcpt("bob@example.net"); err != nil {
		t.Fatal(err)
	}
	w, _ := c.Data()
	msg := strings.Replace(message, "<sub-1@example.com>", "<sub-test-1@example.com>", 1)
	if _, err := w.Write([]byte(msg)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("data: %v", err)
	}
	c.Quit()
	var mode, status, apiKeyID string
	if err := f.pool.QueryRow(ctx, `SELECT mode, status, coalesce(api_key_id,'') FROM emails WHERE project_id = $1`, f.project).Scan(&mode, &status, &apiKeyID); err != nil {
		t.Fatal(err)
	}
	if mode != "test" || status != "test" {
		t.Fatalf("hk_test_ send queued mode=%q status=%q, want test/test (never live outbox)", mode, status)
	}
	if apiKeyID != key.ID {
		t.Fatalf("api_key_id=%q, want the sending key %q", apiKeyID, key.ID)
	}
	var live int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM emails WHERE project_id = $1 AND mode = 'live'`, f.project).Scan(&live); err != nil {
		t.Fatal(err)
	}
	if live != 0 {
		t.Fatalf("live-mode rows=%d, want 0", live)
	}
}

func TestSubmissionRevokedKeyRejectedOnNextData(t *testing.T) {
	f := start(t)
	ctx := context.Background()
	key, liveKey, err := f.st.CreateAPIKey(ctx, f.project, "mid-session", []apikey.Scope{apikey.Send}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	c := dial(t, f.addr, liveKey)
	if err := c.Mail("alice@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := c.Rcpt("bob@example.net"); err != nil {
		t.Fatal(err)
	}
	// Revoke after MAIL/RCPT but before DATA completes.
	if err := f.st.RevokeAPIKey(ctx, f.project, key.ID, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	w, err := c.Data()
	if err != nil {
		t.Logf("DATA rejected at command stage: %v", err)
	} else {
		_, _ = w.Write([]byte(strings.Replace(message, "<sub-1@example.com>", "<sub-revoked-1@example.com>", 1)))
		if err := w.Close(); err == nil {
			t.Fatal("DATA with a key revoked mid-session was accepted")
		} else {
			t.Logf("DATA rejected: %v", err)
		}
	}
	c.Close()
	var count int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM emails WHERE project_id = $1`, f.project).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("revoked-mid-session DATA queued %d emails, want 0", count)
	}
}

func TestSubmissionSuppressedRecipientIsDropped(t *testing.T) {
	f := start(t)
	ctx := context.Background()
	addr := "bob@example.net"
	if _, err := f.st.CreateSuppression(ctx, f.project, "manual", &addr, nil, "manual", nil); err != nil {
		t.Fatal(err)
	}
	c := dial(t, f.addr, f.sendKey)
	if err := c.Mail("alice@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := c.Rcpt("bob@example.net"); err != nil {
		t.Fatal(err)
	}
	w, _ := c.Data()
	w.Write([]byte(message))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	c.Quit()
	var count int
	var id, subject, text string
	if err := emailRow(t, f, &count, &id, &subject, &text); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := f.pool.QueryRow(ctx, `SELECT status FROM emails WHERE id = $1`, id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "suppressed" {
		t.Fatalf("all-suppressed submission status = %q, want suppressed", status)
	}
}

func TestSubmissionRevokedDuringOpenDataRejectedAndTestDoesNotSwallowLive(t *testing.T) {
	f := start(t)
	ctx := context.Background()

	// 1. Key revoked after DATA starts (mid-stream) must be rejected before persistence.
	key, liveKey, err := f.st.CreateAPIKey(ctx, f.project, "stream-revoke", []apikey.Scope{apikey.Send}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	c := dial(t, f.addr, liveKey)
	if err := c.Mail("alice@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := c.Rcpt("bob@example.net"); err != nil {
		t.Fatal(err)
	}
	w, err := c.Data()
	if err != nil {
		t.Fatal(err)
	}
	half := strings.Replace(message, "<sub-1@example.com>", "<sub-stream-revoke@example.com>", 1)
	if _, err := w.Write([]byte(half[:len(half)/2])); err != nil {
		t.Fatal(err)
	}
	if err := f.st.RevokeAPIKey(ctx, f.project, key.ID, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(half[len(half)/2:])); err != nil {
		t.Logf("stream write after revoke: %v", err)
	}
	if err := w.Close(); err == nil {
		t.Fatal("DATA whose key was revoked while streaming was accepted")
	}
	c.Close()
	var count int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM emails WHERE project_id = $1`, f.project).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("emails after revoked mid-stream DATA=%d, want 0", count)
	}

	// 2. Test-mode submission with a Message-ID must not swallow a live submission with the same Message-ID.
	_, testKey, err := f.st.CreateAPIKey(ctx, f.project, "sandbox-idem", []apikey.Scope{apikey.Send}, apikey.Test)
	if err != nil {
		t.Fatal(err)
	}
	sharedMsg := strings.Replace(message, "<sub-1@example.com>", "<shared-msg-1@example.com>", 1)
	for _, tc := range []struct {
		key  string
		want string
	}{
		{testKey, "test"},
		{f.sendKey, "live"},
	} {
		sc := dial(t, f.addr, tc.key)
		if err := sc.Mail("alice@example.com"); err != nil {
			t.Fatal(err)
		}
		if err := sc.Rcpt("bob@example.net"); err != nil {
			t.Fatal(err)
		}
		dw, err := sc.Data()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := dw.Write([]byte(sharedMsg)); err != nil {
			t.Fatal(err)
		}
		if err := dw.Close(); err != nil {
			t.Fatalf("%s send close: %v", tc.want, err)
		}
		sc.Quit()
	}
	var liveCount, totalCount int
	if err := f.pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE mode = 'live') FROM emails WHERE project_id = $1`, f.project).Scan(&totalCount, &liveCount); err != nil {
		t.Fatal(err)
	}
	if totalCount != 2 || liveCount != 1 {
		t.Fatalf("total=%d live=%d after test then live same Message-ID, want 2 total and 1 live", totalCount, liveCount)
	}
}

func TestSubmissionIdempotencyIsolatedFromHTTPAndArbitraryMessageIDs(t *testing.T) {
	f := start(t)
	ctx := context.Background()
	_, testKey, err := f.st.CreateAPIKey(ctx, f.project, "sandbox-iso", []apikey.Scope{apikey.Send}, apikey.Test)
	if err != nil {
		t.Fatal(err)
	}
	sendSMTP := func(key, msgID, subj string) {
		t.Helper()
		c := dial(t, f.addr, key)
		if err := c.Mail("alice@example.com"); err != nil {
			t.Fatal(err)
		}
		if err := c.Rcpt("bob@example.net"); err != nil {
			t.Fatal(err)
		}
		w, err := c.Data()
		if err != nil {
			t.Fatal(err)
		}
		raw := fmt.Sprintf("From: Alice <alice@example.com>\r\nTo: bob@example.net\r\nSubject: %s\r\nMessage-ID: %s\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nhello %s\r\n", subj, msgID, subj)
		if _, err := w.Write([]byte(raw)); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatalf("smtp %s (%s) close: %v", subj, msgID, err)
		}
		c.Quit()
	}

	// Test SMTP Message-ID <abc> must not collide with live SMTP <test:abc> or <abc>.
	sendSMTP(testKey, "<abc>", "smtp-test-abc")
	sendSMTP(f.sendKey, "test:<abc>", "smtp-live-prefixed")
	sendSMTP(f.sendKey, "<abc>", "smtp-live-abc")

	// Caller-chosen HTTP keys (including matching <abc> and smtp:test:<abc>) must not collide with SMTP or between HTTP live/test.
	text := "http body"
	for _, item := range []struct {
		mode, key string
		hash      []byte
	}{
		{"live", "<abc>", []byte("http-live-abc")},
		{"test", "<abc>", []byte("http-test-abc")},
		{"live", "smtp:test:<abc>", []byte("http-live-prefixed")},
	} {
		if _, dup, err := f.st.CreateEmail(ctx, store.CreateEmailInput{
			ProjectID: f.project, Mode: item.mode, Sender: "alice@example.com", Subject: item.mode + "-" + item.key,
			Text: &text, To: []string{"bob@example.net"},
			IdempotencyKey: item.key, IdempotencyTransport: "http", BodyHash: item.hash,
		}); err != nil || dup {
			t.Fatalf("http (%s,%s) create err=%v dup=%v", item.mode, item.key, err, dup)
		}
	}

	var count int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM emails WHERE project_id = $1`, f.project).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 6 {
		t.Fatalf("total distinct emails across namespaces = %d, want 6", count)
	}
}

func TestSubmissionRejectsDeeplyNestedMultipartAndThrottlesAuth(t *testing.T) {
	// Nested multipart exceeding maxWalkDepth must fail cleanly instead of overflowing stack.
	var raw strings.Builder
	raw.WriteString("From: alice@example.com\r\nSubject: deep\r\nContent-Type: multipart/mixed; boundary=b0\r\n\r\n")
	for i := 0; i < maxWalkDepth+2; i++ {
		fmt.Fprintf(&raw, "--b%d\r\nContent-Type: multipart/mixed; boundary=b%d\r\n\r\n", i, i+1)
	}
	fmt.Fprintf(&raw, "--b%d\r\nContent-Type: text/plain\r\n\r\nhi\r\n", maxWalkDepth+2)
	for i := maxWalkDepth + 2; i >= 0; i-- {
		fmt.Fprintf(&raw, "--b%d--\r\n", i)
	}
	if _, err := parseMessage([]byte(raw.String())); err == nil || !strings.Contains(err.Error(), "nesting depth") {
		t.Fatalf("deep multipart err = %v, want nesting depth error", err)
	}

	// Auth failure throttle caps repeated bad attempts from one IP.
	b := &backend{authFails: map[string]authFailureState{}}
	for i := 0; i < maxAuthFailuresPerWindow; i++ {
		if b.authThrottled("203.0.113.5") {
			t.Fatalf("throttled early at attempt %d", i)
		}
		b.recordAuthFailure("203.0.113.5")
	}
	if !b.authThrottled("203.0.113.5") {
		t.Fatal("expected IP to be throttled after maxAuthFailuresPerWindow failures")
	}
	if b.authThrottled("203.0.113.6") {
		t.Fatal("throttle leaked across distinct IPs")
	}
	b.clearAuthFailure("203.0.113.5")
	if b.authThrottled("203.0.113.5") {
		t.Fatal("expected clearAuthFailure to reset throttle")
	}
}
