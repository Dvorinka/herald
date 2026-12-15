package outbox

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// xoauth2Server is a minimal plain-SMTP listener advertising only
// AUTH XOAUTH2 and capturing the AUTH line for assertions.
type xoauth2Server struct {
	host     string
	port     int
	authLine chan string
	raw      chan string
}

func startXOAUTH2Server(t *testing.T) *xoauth2Server {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	s := &xoauth2Server{host: "127.0.0.1", authLine: make(chan string, 1), raw: make(chan string, 1)}
	fmt.Sscanf(ln.Addr().String(), "127.0.0.1:%d", &s.port)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(conn)
		}
	}()
	return s
}

func (s *xoauth2Server) serve(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	write := func(format string, args ...any) { _, _ = fmt.Fprintf(conn, format+"\r\n", args...) }
	write("220 xoauth2.test ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		trimmed := strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(trimmed)
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			_, _ = fmt.Fprintf(conn, "250-xoauth2.test\r\n250-AUTH XOAUTH2\r\n250 OK\r\n")
		case strings.HasPrefix(upper, "AUTH XOAUTH2 "):
			s.authLine <- trimmed
			write("235 2.7.0 Authentication successful")
		case strings.HasPrefix(upper, "AUTH"):
			write("535 5.7.8 authentication rejected")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			write("250 2.1.0 OK")
		case strings.HasPrefix(upper, "RCPT TO:"):
			write("250 2.1.5 OK")
		case upper == "DATA":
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
			write("250 2.0.0 Ok: queued as xoauth2-1")
		case upper == "QUIT":
			write("221 2.0.0 Bye")
			return
		default:
			write("250 OK")
		}
	}
}

type tokenCapture struct {
	mu    sync.Mutex
	form  url.Values
	calls int
}

func (c *tokenCapture) handler(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	c.mu.Lock()
	c.form = r.Form
	c.calls++
	c.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"access_token":"ya29.test-access-token","expires_in":3600,"token_type":"Bearer"}`)
}

func (c *tokenCapture) snapshot() (url.Values, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.form, c.calls
}

// A domain's smtp provider row with auth_method xoauth2 delivers
// through the worker: buildProvider wires the stored OAuth2 trio to a
// token source over the worker's netguard client, the refresh grant
// hits the token endpoint, and the AUTH XOAUTH2 payload carries the
// minted access token for the row's username.
func TestWorkerDeliversViaSMTPXOAUTH2Row(t *testing.T) {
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
	smtpSrv := startXOAUTH2Server(t)
	capture := &tokenCapture{}
	tokenSrv := httptest.NewServer(http.HandlerFunc(capture.handler))
	t.Cleanup(tokenSrv.Close)

	plain, err := store.ProviderCredentials{
		Username: "mailer@example.com", AuthMethod: "xoauth2", OAuthProvider: "google",
		OAuthClientID: "cid-123", OAuthClientSecret: "csecret-xyz", OAuthRefreshToken: "rt-abc-123",
		OAuthTokenURL: tokenSrv.URL,
	}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sealedCreds, err := secret.Seal(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	security := "none"
	row, err := st.CreateProvider(ctx, store.Provider{
		ProjectID: projectID, Name: "oauth relay", Type: "smtp",
		Host: &smtpSrv.host, Port: &smtpSrv.port, Security: &security, CredentialsEncrypted: sealedCreds,
	})
	if err != nil {
		t.Fatal(err)
	}
	smtpType := "smtp"
	sealedDKIM, publicKey := sealedTestDKIM(t, key)
	if _, err := st.CreateDomain(ctx, projectID, "example.com", &smtpType, &row.ID, nil, sealedDKIM, &publicKey); err != nil {
		t.Fatal(err)
	}
	text := "xoauth2 body"
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "XOAUTH2 relay",
		Text: &text, To: []string{"to@example.net"},
	})
	if err != nil {
		t.Fatal(err)
	}

	guard, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	dead, err := provider.NewSMTP("smtp", provider.SMTPConfig{Host: "127.0.0.1", Port: 9, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(st, dead, slog.New(slog.NewTextHandler(io.Discard, nil)), key, "", "", WithNetGuard(guard))
	if processed, err := w.ProcessOnce(ctx); !processed || err != nil {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}

	select {
	case line := <-smtpSrv.authLine:
		encoded, ok := strings.CutPrefix(line, "AUTH XOAUTH2 ")
		if !ok {
			t.Fatalf("AUTH line %q does not use XOAUTH2", line)
		}
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
		if err != nil {
			t.Fatal(err)
		}
		want := "user=mailer@example.com\x01auth=Bearer ya29.test-access-token\x01\x01"
		if string(decoded) != want {
			t.Fatalf("XOAUTH2 payload = %q, want %q", decoded, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("fake SMTP server saw no AUTH XOAUTH2")
	}

	form, calls := capture.snapshot()
	if calls == 0 {
		t.Fatal("token endpoint was never called")
	}
	if form.Get("grant_type") != "refresh_token" || form.Get("refresh_token") != "rt-abc-123" ||
		form.Get("client_id") != "cid-123" || form.Get("client_secret") != "csecret-xyz" {
		t.Fatalf("token form = %v, want the stored refresh-token grant", form)
	}

	got, err := st.GetEmail(ctx, projectID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sent" {
		t.Fatalf("email status=%s, want sent via the xoauth2 row", got.Status)
	}
}
