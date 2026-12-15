package provider

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"fmt"
	"math/big"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

type smtpTestServerOptions struct {
	implicitTLS   bool
	offerStartTLS bool
	certName      string
	username      string
	password      string
	dataReply     string
	// dataHold, when set, blocks the DATA acceptance reply until the
	// channel is closed, holding a send in flight at the server.
	dataHold <-chan struct{}
}

type smtpTestServer struct {
	port     int
	rootCAs  *x509.CertPool
	commands chan string
	auths    chan string
	data     chan string
	errs     chan error
}

func testServerCertificate(t *testing.T, dnsName string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "herald test CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}

	serverKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serverTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: dnsName},
		DNSNames:     []string{dnsName},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	serverDER, err := x509.CreateCertificate(rand.Reader, serverTemplate, ca, &serverKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	return tls.Certificate{Certificate: [][]byte{serverDER, caDER}, PrivateKey: serverKey}, roots
}

func startSMTPTestServer(t *testing.T, opts smtpTestServerOptions) *smtpTestServer {
	t.Helper()
	if opts.certName == "" {
		opts.certName = "localhost"
	}
	if opts.dataReply == "" {
		opts.dataReply = "250 Ok test-message-id"
	}
	cert, roots := testServerCertificate(t, opts.certName)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	_, portText, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	s := &smtpTestServer{
		port: port, rootCAs: roots,
		commands: make(chan string, 256), auths: make(chan string, 16),
		data: make(chan string, 16), errs: make(chan error, 2),
	}
	go s.serve(ln, cert, opts)
	return s
}

func (s *smtpTestServer) serve(ln net.Listener, cert tls.Certificate, opts smtpTestServerOptions) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		s.handle(conn, cert, opts)
	}
}

func (s *smtpTestServer) handle(conn net.Conn, cert tls.Certificate, opts smtpTestServerOptions) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	tlsActive := false
	if opts.implicitTLS {
		tlsConn := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
		if err := tlsConn.Handshake(); err != nil {
			s.errs <- fmt.Errorf("implicit tls handshake: %w", err)
			return
		}
		conn = tlsConn
		tlsActive = true
	}
	reader := bufio.NewReader(conn)
	write := func(line string) { _, _ = fmt.Fprintf(conn, "%s\r\n", line) }
	write("220 localhost ESMTP")
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimSpace(line)
		s.commands <- line
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			switch {
			case tlsActive:
				_, _ = fmt.Fprintf(conn, "250-localhost\r\n250 AUTH PLAIN\r\n")
			case opts.offerStartTLS:
				_, _ = fmt.Fprintf(conn, "250-localhost\r\n250 STARTTLS\r\n")
			default:
				write("250 localhost")
			}
		case upper == "STARTTLS":
			if tlsActive || !opts.offerStartTLS {
				write("502 STARTTLS unavailable")
				continue
			}
			write("220 Ready to start TLS")
			tlsConn := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
			if err := tlsConn.Handshake(); err != nil {
				s.errs <- fmt.Errorf("starttls handshake: %w", err)
				return
			}
			conn = tlsConn
			reader = bufio.NewReader(conn)
			tlsActive = true
		case strings.HasPrefix(upper, "AUTH PLAIN "):
			encoded := strings.TrimSpace(strings.TrimPrefix(line, "AUTH PLAIN "))
			decoded, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				write("535 malformed PLAIN response")
				continue
			}
			identity := string(decoded)
			s.auths <- identity
			if identity == "\x00"+opts.username+"\x00"+opts.password {
				write("235 Authentication successful")
			} else {
				write("535 authentication failed")
			}
		case strings.HasPrefix(upper, "MAIL FROM:"), strings.HasPrefix(upper, "RCPT TO:"):
			write("250 OK")
		case upper == "DATA":
			write("354 End data with <CR><LF>.<CR><LF>")
			var body strings.Builder
			for {
				dataLine, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if dataLine == ".\r\n" {
					break
				}
				body.WriteString(strings.TrimPrefix(dataLine, "."))
			}
			s.data <- body.String()
			if opts.dataHold != nil {
				<-opts.dataHold
			}
			write(opts.dataReply)
		case upper == "QUIT":
			write("221 Bye")
			return
		default:
			write("502 unsupported")
		}
	}
}

func testMessage() Message {
	return Message{
		From: "sender@example.com", To: []string{"to@example.com"},
		Raw: []byte("Subject: TLS wire test\r\n\r\nbody\r\n"),
	}
}

func smtpClient(t *testing.T, srv *smtpTestServer, security, username, password string) *SMTP {
	t.Helper()
	cfg := SMTPConfig{Host: "localhost", Port: srv.port, Username: username, Password: password, Security: security}
	cfg.rootCAs = srv.rootCAs
	p, err := NewSMTP("smtp", cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func commandsSeen(s *smtpTestServer) []string {
	var out []string
	for {
		select {
		case command := <-s.commands:
			out = append(out, command)
		default:
			return out
		}
	}
}

func countPrefix(commands []string, prefix string) int {
	count := 0
	for _, command := range commands {
		if strings.HasPrefix(strings.ToUpper(command), prefix) {
			count++
		}
	}
	return count
}

// waitForCommand polls the server's command channel until a command
// with prefix is seen (the server records QUIT asynchronously after
// the client closes a pooled socket), accumulating everything seen.
func waitForCommand(t *testing.T, srv *smtpTestServer, prefix string) []string {
	t.Helper()
	var seen []string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		seen = append(seen, commandsSeen(srv)...)
		if countPrefix(seen, prefix) > 0 {
			return seen
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s command; seen %#v", prefix, seen)
	return seen
}

func indexCommand(commands []string, exact string) int {
	for i, command := range commands {
		if strings.EqualFold(command, exact) {
			return i
		}
	}
	return -1
}

func TestSMTPSendOverSTARTTLSWithPLAINAuth(t *testing.T) {
	srv := startSMTPTestServer(t, smtpTestServerOptions{
		offerStartTLS: true, username: "mail-user", password: "mail-pass", dataReply: "250 Ok ses-message-id-1",
	})
	p := smtpClient(t, srv, "starttls", "mail-user", "mail-pass")
	providerID, err := p.Send(context.Background(), testMessage())
	if err != nil {
		t.Fatal(err)
	}
	if providerID != "ses-message-id-1" {
		t.Fatalf("provider id %q, want SES acceptance id", providerID)
	}
	select {
	case identity := <-srv.auths:
		if identity != "\x00mail-user\x00mail-pass" {
			t.Fatalf("PLAIN identity %q", identity)
		}
	case <-time.After(time.Second):
		t.Fatal("server saw no PLAIN auth")
	}
	select {
	case raw := <-srv.data:
		if !strings.Contains(raw, "Subject: TLS wire test") {
			t.Fatalf("server data missing message:\n%s", raw)
		}
	case <-time.After(time.Second):
		t.Fatal("server saw no message data")
	}
	commands := commandsSeen(srv)
	if countPrefix(commands, "EHLO") != 2 {
		t.Fatalf("EHLO count=%d, want one before and one after STARTTLS: %#v", countPrefix(commands, "EHLO"), commands)
	}
	starttls, mail := indexCommand(commands, "STARTTLS"), -1
	for i, command := range commands {
		if strings.HasPrefix(strings.ToUpper(command), "MAIL FROM:") {
			mail = i
			break
		}
	}
	if starttls < 0 || mail < 0 || starttls > mail {
		t.Fatalf("STARTTLS/mail order wrong: %#v", commands)
	}
}

func TestSMTPSendOverImplicitTLSWithPLAINAuth(t *testing.T) {
	srv := startSMTPTestServer(t, smtpTestServerOptions{
		implicitTLS: true, username: "mail-user", password: "mail-pass", dataReply: "250 2.0.0 Ok: queued as postfix-queue-id-1",
	})
	p := smtpClient(t, srv, "tls", "mail-user", "mail-pass")
	providerID, err := p.Send(context.Background(), testMessage())
	if err != nil {
		t.Fatal(err)
	}
	if providerID != "postfix-queue-id-1" {
		t.Fatalf("provider id %q, want relay queue id", providerID)
	}
	select {
	case identity := <-srv.auths:
		if identity != "\x00mail-user\x00mail-pass" {
			t.Fatalf("PLAIN identity %q", identity)
		}
	case <-time.After(time.Second):
		t.Fatal("server saw no PLAIN auth")
	}
	select {
	case raw := <-srv.data:
		if !strings.Contains(raw, "body") {
			t.Fatalf("server data missing body:\n%s", raw)
		}
	case <-time.After(time.Second):
		t.Fatal("server saw no message data")
	}
	commands := commandsSeen(srv)
	if countPrefix(commands, "EHLO") != 1 || indexCommand(commands, "STARTTLS") >= 0 {
		t.Fatalf("implicit TLS sent wrong command sequence: %#v", commands)
	}
}

func TestSMTPRefusesUntrustedCertificate(t *testing.T) {
	srv := startSMTPTestServer(t, smtpTestServerOptions{implicitTLS: true})
	p := smtpClient(t, srv, "tls", "", "")
	p.cfg.rootCAs = x509.NewCertPool()
	if _, err := p.Send(context.Background(), testMessage()); err == nil {
		t.Fatal("untrusted certificate accepted")
	} else if !IsTransient(err) {
		t.Fatalf("untrusted certificate error should stay retryable before handoff: %v", err)
	}
	if countPrefix(commandsSeen(srv), "MAIL FROM:") != 0 {
		t.Fatal("message handoff happened after certificate failure")
	}
}

func TestSMTPRefusesCertificateNameMismatch(t *testing.T) {
	srv := startSMTPTestServer(t, smtpTestServerOptions{implicitTLS: true, certName: "smtp.example"})
	p := smtpClient(t, srv, "tls", "", "")
	if _, err := p.Send(context.Background(), testMessage()); err == nil {
		t.Fatal("certificate name mismatch accepted")
	} else if !IsTransient(err) {
		t.Fatalf("certificate name mismatch should stay retryable before handoff: %v", err)
	}
	if countPrefix(commandsSeen(srv), "MAIL FROM:") != 0 {
		t.Fatal("message handoff happened after certificate failure")
	}
}

func TestSMTPAuthRejectionIsPermanent(t *testing.T) {
	srv := startSMTPTestServer(t, smtpTestServerOptions{
		implicitTLS: true, username: "mail-user", password: "right-pass",
	})
	p := smtpClient(t, srv, "tls", "mail-user", "wrong-pass")
	if _, err := p.Send(context.Background(), testMessage()); err == nil {
		t.Fatal("bad PLAIN credentials accepted")
	} else if !IsPermanent(err) {
		t.Fatalf("535 auth rejection should be permanent: %v", err)
	}
	if countPrefix(commandsSeen(srv), "MAIL FROM:") != 0 {
		t.Fatal("message handoff happened after auth rejection")
	}
}

func TestSMTPTestConnectionAuthenticatesWithoutSendingMail(t *testing.T) {
	srv := startSMTPTestServer(t, smtpTestServerOptions{username: "mail-user", password: "mail-pass"})
	p := smtpClient(t, srv, "none", "mail-user", "mail-pass")
	if err := p.TestConnection(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case identity := <-srv.auths:
		if identity != "\x00mail-user\x00mail-pass" {
			t.Fatalf("PLAIN identity %q", identity)
		}
	case <-time.After(time.Second):
		t.Fatal("server saw no PLAIN auth")
	}
	commands := commandsSeen(srv)
	if countPrefix(commands, "MAIL FROM:") != 0 || countPrefix(commands, "RCPT TO:") != 0 || countPrefix(commands, "DATA") != 0 {
		t.Fatalf("connection test sent mail commands: %#v", commands)
	}
}

func TestSMTPTestConnectionRejectsBadCredentials(t *testing.T) {
	srv := startSMTPTestServer(t, smtpTestServerOptions{username: "mail-user", password: "right-pass"})
	p := smtpClient(t, srv, "none", "mail-user", "wrong-pass")
	err := p.TestConnection(context.Background())
	if err == nil {
		t.Fatal("bad PLAIN credentials accepted by connection test")
	} else if !IsPermanent(err) {
		t.Fatalf("535 auth rejection should be permanent: %v", err)
	}
	if countPrefix(commandsSeen(srv), "MAIL FROM:") != 0 {
		t.Fatal("connection test handed off mail after auth rejection")
	}
}

func TestSMTPTestConnectionUnreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, portText, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewSMTP("smtp", SMTPConfig{Host: "127.0.0.1", Port: port, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.TestConnection(context.Background()); err == nil {
		t.Fatal("connection test to a closed port succeeded")
	}
}

func TestSMTPSendsReusePooledConnection(t *testing.T) {
	srv := startSMTPTestServer(t, smtpTestServerOptions{username: "mail-user", password: "mail-pass"})
	p := smtpClient(t, srv, "none", "mail-user", "mail-pass")
	for i := 0; i < 3; i++ {
		if _, err := p.Send(context.Background(), testMessage()); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	commands := commandsSeen(srv)
	if got := countPrefix(commands, "EHLO"); got != 1 {
		t.Fatalf("EHLO count=%d, want 1 pooled connection for 3 sends: %#v", got, commands)
	}
	if got := countPrefix(commands, "AUTH PLAIN"); got != 1 {
		t.Fatalf("AUTH count=%d, want 1: %#v", got, commands)
	}
	if got := countPrefix(commands, "MAIL FROM:"); got != 3 {
		t.Fatalf("MAIL count=%d, want 3: %#v", got, commands)
	}
}

func TestSMTPFailedSendDiscardsConnection(t *testing.T) {
	srv := startSMTPTestServer(t, smtpTestServerOptions{dataReply: "552 rejected"})
	p := smtpClient(t, srv, "none", "", "")
	if _, err := p.Send(context.Background(), testMessage()); err == nil {
		t.Fatal("expected DATA rejection")
	}
	commandsSeen(srv)
	// The rejected send's connection must not be pooled: the next send
	// dials anew (a second EHLO) rather than reusing the tainted session.
	if _, err := p.Send(context.Background(), testMessage()); err == nil {
		t.Fatal("expected second DATA rejection on the fresh connection")
	}
	commands := commandsSeen(srv)
	if got := countPrefix(commands, "EHLO"); got != 1 {
		t.Fatalf("second send EHLO count=%d, want 1 fresh connection: %#v", got, commands)
	}
}

// Close must shut idle pooled sockets at once (QUIT on the wire),
// not leave them for the server to reap — an evicted cached SMTP
// adapter otherwise leaks one socket per eviction. Idempotent.
func TestSMTPCloseClosesIdlePooledConnection(t *testing.T) {
	srv := startSMTPTestServer(t, smtpTestServerOptions{})
	p := smtpClient(t, srv, "none", "", "")
	if _, err := p.Send(context.Background(), testMessage()); err != nil {
		t.Fatal(err)
	}
	<-srv.data
	commandsSeen(srv) // drain EHLO/MAIL/RCPT/DATA; the conn now sits idle in the pool

	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	waitForCommand(t, srv, "QUIT")
	// Idempotent: a second Close neither panics nor re-closes.
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
}

// A connection a send is still holding when Close runs is not idle,
// so Close leaves it alone; when the in-flight send finishes and
// releases it, release must close it instead of pooling it.
func TestSMTPCloseClosesConnectionReturnedAfterClose(t *testing.T) {
	hold := make(chan struct{})
	srv := startSMTPTestServer(t, smtpTestServerOptions{dataHold: hold})
	p := smtpClient(t, srv, "none", "", "")

	type result struct {
		id  string
		err error
	}
	done := make(chan result, 1)
	go func() {
		id, err := p.Send(context.Background(), testMessage())
		done <- result{id: id, err: err}
	}()

	// The server has the DATA body and is holding its 250: the send
	// is in flight on a checked-out connection.
	select {
	case <-srv.data:
	case <-time.After(3 * time.Second):
		t.Fatal("server received no DATA")
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	close(hold) // let the acceptance reply through; the send completes

	select {
	case res := <-done:
		if res.err != nil {
			t.Fatalf("in-flight send failed after Close: %v", res.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight send did not finish")
	}
	// Release after Close closed the returned connection (QUIT)
	// rather than pooling a socket on a closed provider.
	waitForCommand(t, srv, "QUIT")
}

func TestAcceptanceID(t *testing.T) {
	tests := []struct {
		response string
		want     string
	}{
		{"Ok 01010160d7de98d8-example-000000", "01010160d7de98d8-example-000000"},
		{"2.0.0 Ok: queued as postfix-id-1", "postfix-id-1"},
		{"2.0.0 OK: QUEUED AS uppercase-id", "uppercase-id"},
		{"2.6.0 message accepted for delivery", "2.6.0 message accepted for delivery"},
		{"İqueued as unicode-safe", "unicode-safe"},
		{"İqueued as ", "İqueued as"},
	}
	for _, tt := range tests {
		if got := acceptanceID(tt.response); got != tt.want {
			t.Errorf("acceptanceID(%q)=%q, want %q", tt.response, got, tt.want)
		}
	}
}
