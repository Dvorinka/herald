package outbox

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func allowLocalGuard(t *testing.T) *netguard.Guard {
	t.Helper()
	g, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func sealedTestDKIM(t *testing.T, key secret.Key) ([]byte, string) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})
	sealed, err := secret.Seal(key, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return sealed, base64.StdEncoding.EncodeToString(pubDER)
}

func TestDomainProviderRowDeliversWithItsOwnCredentials(t *testing.T) {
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
	key := secret.Key{}
	sink := startSMTPSink(t)

	plain, err := store.ProviderCredentials{Username: "relayuser", Password: "relaypass"}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sealedCreds, err := secret.Seal(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	security := "none"
	row, err := st.CreateProvider(ctx, store.Provider{
		ProjectID: projectID, Name: "local relay", Type: "smtp",
		Host: &sink.host, Port: &sink.port, Security: &security, CredentialsEncrypted: sealedCreds,
	})
	if err != nil {
		t.Fatal(err)
	}
	smtpType := "smtp"
	sealedDKIM, publicKey := sealedTestDKIM(t, key)
	if _, err := st.CreateDomain(ctx, projectID, "example.com", &smtpType, &row.ID, nil, sealedDKIM, &publicKey); err != nil {
		t.Fatal(err)
	}
	text := "via domain provider"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Per-domain", Text: &text, To: []string{"to@example.net"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// The instance provider points at a dead port; only the domain's row can deliver.
	dead, err := provider.NewSMTP("smtp", provider.SMTPConfig{Host: "127.0.0.1", Port: 9, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	processed, err := NewWorker(st, dead, slog.New(slog.NewTextHandler(io.Discard, nil)), key, "", "", WithGuard(allowLocalGuard(t))).ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	select {
	case raw := <-sink.raw:
		if !strings.Contains(raw, "Subject: Per-domain") || !strings.HasPrefix(raw, "DKIM-Signature:") {
			t.Fatalf("unexpected message via domain provider:\n%s", raw)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("domain provider sink received no message")
	}
	got, err := st.GetEmail(ctx, projectID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sent" {
		t.Fatalf("email status=%s, want sent", got.Status)
	}
	var attemptedProviderID, checkedProviderID string
	if err := pool.QueryRow(ctx, `SELECT data->>'provider_id' FROM events WHERE subject_id = $1 AND type = 'email.attempted'`, e.ID).Scan(&attemptedProviderID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT data->>'provider_id' FROM events WHERE subject_id = $1 AND type = 'email.suppression_checked'`, e.ID).Scan(&checkedProviderID); err != nil {
		t.Fatal(err)
	}
	if attemptedProviderID != row.ID || checkedProviderID != row.ID {
		t.Fatalf("event provider_ids attempted=%q checked=%q, want %q", attemptedProviderID, checkedProviderID, row.ID)
	}
}

func TestProjectDefaultProviderDeliversWhenDomainSelectsNone(t *testing.T) {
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
	key := secret.Key{}
	sink := startSMTPSink(t)

	plain, err := store.ProviderCredentials{Username: "relayuser", Password: "relaypass"}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sealedCreds, err := secret.Seal(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	security := "none"
	row, err := st.CreateProvider(ctx, store.Provider{
		ProjectID: projectID, Name: "local relay", Type: "smtp",
		Host: &sink.host, Port: &sink.port, Security: &security, CredentialsEncrypted: sealedCreds,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateProject(ctx, "acme", "Acme", &row.ID, nil, nil, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	// The sending domain exists but selects no provider of its own.
	smtpType := "smtp"
	sealedDKIM, publicKey := sealedTestDKIM(t, key)
	if _, err := st.CreateDomain(ctx, projectID, "example.com", &smtpType, nil, nil, sealedDKIM, &publicKey); err != nil {
		t.Fatal(err)
	}
	text := "via project default provider"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Project default", Text: &text, To: []string{"to@example.net"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// The instance provider points at a dead port; only the project
	// default row can deliver.
	dead, err := provider.NewSMTP("smtp", provider.SMTPConfig{Host: "127.0.0.1", Port: 9, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	processed, err := NewWorker(st, dead, slog.New(slog.NewTextHandler(io.Discard, nil)), key, "", "", WithGuard(allowLocalGuard(t))).ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	select {
	case raw := <-sink.raw:
		if !strings.Contains(raw, "Subject: Project default") || !strings.HasPrefix(raw, "DKIM-Signature:") {
			t.Fatalf("unexpected message via project default provider:\n%s", raw)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("project default provider sink received no message")
	}
	got, err := st.GetEmail(ctx, projectID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sent" {
		t.Fatalf("email status=%s, want sent", got.Status)
	}
	var attemptedProviderID string
	if err := pool.QueryRow(ctx, `SELECT data->>'provider_id' FROM events WHERE subject_id = $1 AND type = 'email.attempted'`, e.ID).Scan(&attemptedProviderID); err != nil {
		t.Fatal(err)
	}
	if attemptedProviderID != row.ID {
		t.Fatalf("attempted provider_id=%q, want %q", attemptedProviderID, row.ID)
	}
}

func TestNoProviderConfiguredFailsTheEmail(t *testing.T) {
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
	text := "nowhere to send"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "No provider", Text: &text, To: []string{"to@example.net"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// A worker with no instance provider and no domain selection still
	// claims the row, then fails it permanently instead of looping.
	processed, err := NewWorker(st, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), secret.Key{}, "", "").ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	got, err := st.GetEmail(ctx, projectID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "failed" {
		t.Fatalf("email status=%s, want failed", got.Status)
	}
	var detail string
	if err := pool.QueryRow(ctx, `SELECT data->>'detail' FROM events WHERE subject_id = $1 AND type = 'email.failed'`, e.ID).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, "No usable outbound provider") {
		t.Fatalf("failure detail=%q", detail)
	}
}

func TestDomainSMTPProviderBlockedByDefaultGuard(t *testing.T) {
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
	key := secret.Key{}
	sink := startSMTPSink(t)
	plain, err := store.ProviderCredentials{Username: "u", Password: "p"}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sealedCreds, err := secret.Seal(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	security := "none"
	row, err := st.CreateProvider(ctx, store.Provider{
		ProjectID: projectID, Name: "loopback", Type: "smtp",
		Host: &sink.host, Port: &sink.port, Security: &security, CredentialsEncrypted: sealedCreds,
	})
	if err != nil {
		t.Fatal(err)
	}
	smtpType := "smtp"
	sealedDKIM, publicKey := sealedTestDKIM(t, key)
	if _, err := st.CreateDomain(ctx, projectID, "example.com", &smtpType, &row.ID, nil, sealedDKIM, &publicKey); err != nil {
		t.Fatal(err)
	}
	text := "blocked"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Blocked", Text: &text, To: []string{"to@example.net"},
	})
	if err != nil {
		t.Fatal(err)
	}
	processed, err := NewWorker(st, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), key, "", "").ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	got, err := st.GetEmail(ctx, projectID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status == "sent" || got.LastError == nil || !strings.Contains(*got.LastError, "private, local or non-public") {
		t.Fatalf("expected default guard to block loopback DB SMTP provider, got status=%s last_error=%v", got.Status, got.LastError)
	}
}
