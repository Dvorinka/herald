package smtpd

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/smtp"
	"net/textproto"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func createProject(t *testing.T, st *store.Store, slug string) store.Project {
	t.Helper()
	project, _, _, err := st.CreateProject(context.Background(), slug, slug, []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	return project
}

func createDomain(t *testing.T, pool *pgxpool.Pool, st *store.Store, projectID, name string, receiving bool) {
	t.Helper()
	_, err := st.CreateDomain(context.Background(), projectID, name, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !receiving {
		if _, err := pool.Exec(context.Background(), `UPDATE domains SET receiving = false WHERE name = $1`, name); err != nil {
			t.Fatal(err)
		}
	}
}

func startTestServer(t *testing.T, st *store.Store, opts Options) string {
	t.Helper()
	opts.Domain = "mx.test"
	if opts.MaxMessageBytes == 0 {
		opts.MaxMessageBytes = 1024
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	server := New(st, log, opts)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	errc := make(chan error, 1)
	go func() { errc <- server.Serve(ln) }()
	t.Cleanup(func() {
		_ = server.Close()
		select {
		case err := <-errc:
			if err != nil && !errors.Is(err, net.ErrClosed) {
				t.Errorf("serve: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Error("server did not stop")
		}
	})
	return ln.Addr().String()
}

func smtpClient(t *testing.T, addr string) *smtp.Client {
	t.Helper()
	client, err := smtp.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func sendRaw(t *testing.T, client *smtp.Client, from string, rcpts []string, raw []byte) error {
	t.Helper()
	if err := client.Mail(from); err != nil {
		return err
	}
	for _, rcpt := range rcpts {
		if err := client.Rcpt(rcpt); err != nil {
			return err
		}
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := writer.Write(raw); err != nil {
		return err
	}
	return writer.Close()
}

func smtpErrCode(err error) int {
	var protoErr *textproto.Error
	if errors.As(err, &protoErr) {
		return protoErr.Code
	}
	return 0
}

func rawMessage() []byte {
	return []byte("From: Sender <sender@example.net>\r\n" +
		"To: Anyone <anyone@in.example>\r\n" +
		"Subject: MX round trip\r\n" +
		"Message-ID: <mx-roundtrip@example.net>\r\n" +
		"\r\n" +
		"Hello over SMTP.\r\n" +
		".leading dot stays one dot\r\n")
}

func TestMXRoundTripStoresByteIdenticalRaw(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	project := createProject(t, st, "mx-roundtrip")
	createDomain(t, pool, st, project.ID, "in.example", true)
	addr := startTestServer(t, st, Options{})
	client := smtpClient(t, addr)

	raw := rawMessage()
	if err := sendRaw(t, client, "sender@example.net", []string{"anyone@in.example"}, raw); err != nil {
		t.Fatalf("send raw: %v", err)
	}
	if err := client.Quit(); err != nil {
		t.Fatalf("quit: %v", err)
	}

	messages, _, err := st.ListInbound(context.Background(), project.ID, store.InboundFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 {
		t.Fatalf("got %d inbound messages, want 1", len(messages))
	}
	stored, err := st.GetInboundRaw(context.Background(), project.ID, messages[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, raw) {
		t.Fatalf("raw mutated\nstored: %q\nwant:   %q", stored, raw)
	}
	if messages[0].Source != "smtp" {
		t.Fatalf("source %q, want smtp", messages[0].Source)
	}
	if len(messages[0].EnvelopeRecipients) != 1 || messages[0].EnvelopeRecipients[0] != "anyone@in.example" {
		t.Fatalf("recipients %#v", messages[0].EnvelopeRecipients)
	}
}

func TestMXRejectsUnknownAndNonReceivingDomains(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	project := createProject(t, st, "mx-reject")
	createDomain(t, pool, st, project.ID, "off.example", false)
	addr := startTestServer(t, st, Options{})

	for _, recipient := range []string{"anyone@unknown.example", "anyone@off.example"} {
		client := smtpClient(t, addr)
		if err := client.Mail("sender@example.net"); err != nil {
			t.Fatal(err)
		}
		err := client.Rcpt(recipient)
		if smtpErrCode(err) != 550 {
			t.Fatalf("RCPT %s error %v, want 550", recipient, err)
		}
		client.Close()
	}
}

func TestMXRoutesOneMessageToEachRecipientProject(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	first := createProject(t, st, "mx-first")
	second := createProject(t, st, "mx-second")
	createDomain(t, pool, st, first.ID, "first.example", true)
	createDomain(t, pool, st, second.ID, "second.example", true)
	addr := startTestServer(t, st, Options{})
	client := smtpClient(t, addr)

	raw := rawMessage()
	if err := sendRaw(t, client, "sender@example.net", []string{"one@first.example", "two@second.example"}, raw); err != nil {
		t.Fatalf("send raw: %v", err)
	}
	for _, test := range []struct {
		project   store.Project
		recipient string
	}{{first, "one@first.example"}, {second, "two@second.example"}} {
		messages, _, err := st.ListInbound(context.Background(), test.project.ID, store.InboundFilter{Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		if len(messages) != 1 {
			t.Fatalf("project %s got %d inbound messages, want 1", test.project.ID, len(messages))
		}
		if len(messages[0].EnvelopeRecipients) != 1 || messages[0].EnvelopeRecipients[0] != test.recipient {
			t.Fatalf("project %s recipients %#v", test.project.ID, messages[0].EnvelopeRecipients)
		}
		stored, err := st.GetInboundRaw(context.Background(), test.project.ID, messages[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(stored, raw) {
			t.Fatalf("project %s raw mutated", test.project.ID)
		}
	}
}

func TestMXCapsConnectionsPerIP(t *testing.T) {
	st := store.New(testdb.New(t))
	addr := startTestServer(t, st, Options{MaxConnectionsPerIP: 1})

	first := smtpClient(t, addr)
	if err := first.Hello("first.test"); err != nil {
		t.Fatal(err)
	}
	second := smtpClient(t, addr)
	err := second.Hello("second.test")
	if smtpErrCode(err) != 451 {
		t.Fatalf("second EHLO error %v, want 451", err)
	}
}

func TestMXRejectsOversizeMessage(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	project := createProject(t, st, "mx-oversize")
	createDomain(t, pool, st, project.ID, "in.example", true)
	addr := startTestServer(t, st, Options{MaxMessageBytes: 80})
	client := smtpClient(t, addr)

	raw := []byte("Subject: too large\r\n\r\n" + strings.Repeat("x", 100) + "\r\n")
	err := sendRaw(t, client, "sender@example.net", []string{"anyone@in.example"}, raw)
	if smtpErrCode(err) != 552 {
		t.Fatalf("DATA error %v, want 552", err)
	}
}

func TestMXReturns451WhenStorageFails(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	project := createProject(t, st, "mx-storage")
	createDomain(t, pool, st, project.ID, "in.example", true)
	addr := startTestServer(t, st, Options{})
	client := smtpClient(t, addr)

	if err := client.Mail("sender@example.net"); err != nil {
		t.Fatal(err)
	}
	if err := client.Rcpt("anyone@in.example"); err != nil {
		t.Fatal(err)
	}
	pool.Close()
	writer, err := client.Data()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(rawMessage()); err != nil {
		t.Fatal(err)
	}
	err = writer.Close()
	if smtpErrCode(err) != 451 {
		t.Fatalf("DATA error %v, want 451", err)
	}
}

func TestMXRecordsPeerIPAndRunsOnAcceptOnce(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	project := createProject(t, st, "mx-onaccept")
	createDomain(t, pool, st, project.ID, "in.example", true)
	var calls atomic.Int32
	addr := startTestServer(t, st, Options{
		OnAccept: func(_ context.Context, projectID string, recipients []string, raw []byte) {
			if projectID != project.ID || len(recipients) != 1 || len(raw) == 0 {
				t.Errorf("unexpected OnAccept args: %q %v %d", projectID, recipients, len(raw))
			}
			calls.Add(1)
		},
	})
	raw := rawMessage()
	for i := 0; i < 2; i++ {
		c := smtpClient(t, addr)
		if err := sendRaw(t, c, "sender@example.net", []string{"anyone@in.example"}, raw); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
		_ = c.Quit()
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("OnAccept called %d times, want 1 (duplicate retry must skip)", got)
	}
	messages, _, err := st.ListInbound(context.Background(), project.ID, store.InboundFilter{Limit: 10})
	if err != nil || len(messages) != 1 {
		t.Fatalf("messages len=%d err=%v", len(messages), err)
	}
	if messages[0].PusherIP == nil || *messages[0].PusherIP != "127.0.0.1" {
		t.Fatalf("pusher_ip = %v, want 127.0.0.1", messages[0].PusherIP)
	}
}

func selfSignedTLS(t *testing.T, cn string) tls.Certificate {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: cn},
		DNSNames:     []string{cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
}

func TestMXStartTLSHandshake(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	project := createProject(t, st, "mx-tls")
	createDomain(t, pool, st, project.ID, "in.example", true)
	cert := selfSignedTLS(t, "mx.test")
	addr := startTestServer(t, st, Options{
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
	})
	client := smtpClient(t, addr)
	if ok, _ := client.Extension("STARTTLS"); !ok {
		t.Fatal("STARTTLS not advertised")
	}
	if ok, _ := client.Extension("8BITMIME"); !ok {
		t.Fatal("8BITMIME not advertised")
	}
	if err := client.StartTLS(&tls.Config{ServerName: "mx.test", InsecureSkipVerify: true}); err != nil {
		t.Fatalf("StartTLS: %v", err)
	}
	if err := sendRaw(t, client, "sender@example.net", []string{"anyone@in.example"}, rawMessage()); err != nil {
		t.Fatalf("send over STARTTLS: %v", err)
	}
	_ = client.Quit()
}
