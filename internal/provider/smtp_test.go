package provider

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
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
	// authMech advertises one AUTH mechanism in EHLO (default PLAIN over
	// TLS). xoauthToken is the XOAUTH2 bearer token the server accepts.
	authMech      string
	xoauthToken   string
	pipelining    bool
	rejectRcpt    string // substring of a RCPT address answered 550
	cramChallenge string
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
			var lines []string
			lines = append(lines, "250-localhost")
			if opts.pipelining {
				lines = append(lines, "250-PIPELINING")
			}
			mech := opts.authMech
			if mech == "" && tlsActive {
				mech = "PLAIN"
			}
			switch {
			case mech != "":
				lines = append(lines, "250 AUTH "+mech)
			case opts.offerStartTLS && !tlsActive:
				lines = append(lines, "250 STARTTLS")
			default:
				lines = append(lines, "250 localhost")
			}
			for _, l := range lines {
				write(l)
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
		case upper == "AUTH LOGIN":
			write("334 " + base64.StdEncoding.EncodeToString([]byte("Username:")))
			userLine, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			s.commands <- strings.TrimSpace(userLine)
			passLine, err := func() (string, error) {
				write("334 " + base64.StdEncoding.EncodeToString([]byte("Password:")))
				return reader.ReadString('\n')
			}()
			if err != nil {
				return
			}
			s.commands <- strings.TrimSpace(passLine)
			ud, uerr := base64.StdEncoding.DecodeString(strings.TrimSpace(userLine))
			pd, perr := base64.StdEncoding.DecodeString(strings.TrimSpace(passLine))
			s.auths <- "LOGIN:" + string(ud) + ":" + string(pd)
			if uerr == nil && perr == nil && string(ud) == opts.username && string(pd) == opts.password {
				write("235 Authentication successful")
			} else {
				write("535 authentication failed")
			}
		case upper == "AUTH CRAM-MD5":
			challenge := opts.cramChallenge
			if challenge == "" {
				challenge = "<1896.697170952@postoffice.example>"
			}
			write("334 " + base64.StdEncoding.EncodeToString([]byte(challenge)))
			respLine, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			s.commands <- strings.TrimSpace(respLine)
			decoded, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(respLine))
			mac := hmac.New(md5.New, []byte(opts.password))
			_, _ = mac.Write([]byte(challenge))
			want := opts.username + " " + hex.EncodeToString(mac.Sum(nil))
			s.auths <- "CRAM-MD5:" + string(decoded)
			if derr == nil && string(decoded) == want {
				write("235 Authentication successful")
			} else {
				write("535 authentication failed")
			}
		case strings.HasPrefix(upper, "AUTH XOAUTH2 "):
			encoded := strings.TrimSpace(line[len("AUTH XOAUTH2 "):])
			decoded, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				write("535 malformed XOAUTH2 response")
				continue
			}
			s.auths <- string(decoded)
			want := "user=" + opts.username + "\x01auth=Bearer " + opts.xoauthToken + "\x01\x01"
			if string(decoded) == want {
				write("235 Authentication successful")
			} else {
				write("535 authentication failed")
			}
		case strings.HasPrefix(upper, "MAIL FROM:"):
			write("250 OK")
		case strings.HasPrefix(upper, "RCPT TO:"):
			if opts.rejectRcpt != "" && strings.Contains(line, opts.rejectRcpt) {
				write("550 5.1.1 recipient rejected")
				continue
			}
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

func TestSMTPAuthLoginAuto(t *testing.T) {
	srv := startSMTPTestServer(t, smtpTestServerOptions{authMech: "LOGIN", username: "mail-user", password: "mail-pass"})
	p := smtpClient(t, srv, "none", "mail-user", "mail-pass")
	if _, err := p.Send(context.Background(), testMessage()); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-srv.auths:
		if got != "LOGIN:mail-user:mail-pass" {
			t.Fatalf("LOGIN auth %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("server saw no LOGIN auth")
	}
}

func TestSMTPAuthLoginExplicitRejectsBadPassword(t *testing.T) {
	srv := startSMTPTestServer(t, smtpTestServerOptions{authMech: "LOGIN", username: "mail-user", password: "right-pass"})
	p := smtpClient(t, srv, "none", "mail-user", "wrong-pass")
	p.cfg.AuthMethod = "login"
	if _, err := p.Send(context.Background(), testMessage()); err == nil {
		t.Fatal("bad LOGIN password accepted")
	} else if !IsPermanent(err) {
		t.Fatalf("535 LOGIN rejection should be permanent: %v", err)
	}
}

func TestSMTPAuthCramMD5(t *testing.T) {
	srv := startSMTPTestServer(t, smtpTestServerOptions{authMech: "CRAM-MD5", username: "mail-user", password: "mail-pass"})
	p := smtpClient(t, srv, "none", "mail-user", "mail-pass")
	p.cfg.AuthMethod = "cram-md5"
	if _, err := p.Send(context.Background(), testMessage()); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-srv.auths:
		if !strings.HasPrefix(got, "CRAM-MD5:mail-user ") {
			t.Fatalf("CRAM-MD5 response %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("server saw no CRAM-MD5 auth")
	}
}

func TestSMTPAuthXOAUTH2(t *testing.T) {
	srv := startSMTPTestServer(t, smtpTestServerOptions{authMech: "XOAUTH2", username: "mail-user", xoauthToken: "access-token-1"})
	p := smtpClient(t, srv, "none", "mail-user", "")
	p.cfg.AuthMethod = "xoauth2"
	p.cfg.OAuthTokenSource = func(context.Context) (string, error) { return "access-token-1", nil }
	if _, err := p.Send(context.Background(), testMessage()); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-srv.auths:
		want := "user=mail-user\x01auth=Bearer access-token-1\x01\x01"
		if got != want {
			t.Fatalf("XOAUTH2 payload %q, want %q", got, want)
		}
	case <-time.After(time.Second):
		t.Fatal("server saw no XOAUTH2 auth")
	}
}

func TestSMTPAuthXOAUTH2AutoPrefersTokenSource(t *testing.T) {
	srv := startSMTPTestServer(t, smtpTestServerOptions{authMech: "XOAUTH2", username: "mail-user", xoauthToken: "tok-auto"})
	p := smtpClient(t, srv, "none", "mail-user", "unused-pass")
	p.cfg.OAuthTokenSource = func(context.Context) (string, error) { return "tok-auto", nil }
	if _, err := p.Send(context.Background(), testMessage()); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-srv.auths:
		if !strings.Contains(got, "auth=Bearer tok-auto") {
			t.Fatalf("auto XOAUTH2 payload %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("server saw no auth")
	}
}

func TestSMTPNewRejectsBadAuthMethod(t *testing.T) {
	if _, err := NewSMTP("smtp", SMTPConfig{Host: "localhost", AuthMethod: "oauth"}); err == nil {
		t.Fatal("unknown auth method accepted")
	}
}

func TestSMTPPipeliningSuccess(t *testing.T) {
	srv := startSMTPTestServer(t, smtpTestServerOptions{pipelining: true})
	p := smtpClient(t, srv, "none", "", "")
	msg := testMessage()
	msg.To = []string{"one@example.com", "two@example.com"}
	if _, err := p.Send(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	select {
	case <-srv.data:
	case <-time.After(time.Second):
		t.Fatal("server saw no pipelined message data")
	}
	commands := commandsSeen(srv)
	if countPrefix(commands, "RCPT TO:") != 2 || countPrefix(commands, "MAIL FROM:") != 1 {
		t.Fatalf("pipelined commands=%#v", commands)
	}
	// MAIL and both RCPTs precede DATA on the wire.
	mailIdx, dataIdx := -1, -1
	rcptIdx := []int{}
	for i, c := range commands {
		u := strings.ToUpper(c)
		switch {
		case strings.HasPrefix(u, "MAIL FROM:"):
			mailIdx = i
		case strings.HasPrefix(u, "RCPT TO:"):
			rcptIdx = append(rcptIdx, i)
		case u == "DATA":
			dataIdx = i
		}
	}
	if mailIdx < 0 || len(rcptIdx) != 2 || dataIdx < 0 || !(mailIdx < rcptIdx[0] && rcptIdx[1] < dataIdx) {
		t.Fatalf("pipelined order mail=%d rcpts=%v data=%d: %#v", mailIdx, rcptIdx, dataIdx, commands)
	}
}

func TestSMTPPipeliningPartialRcptRejection(t *testing.T) {
	srv := startSMTPTestServer(t, smtpTestServerOptions{pipelining: true, rejectRcpt: "bad@"})
	p := smtpClient(t, srv, "none", "", "")
	msg := testMessage()
	msg.To = []string{"good@example.com", "bad@example.com", "later@example.com"}
	_, err := p.Send(context.Background(), msg)
	if err == nil {
		t.Fatal("pipelined 550 recipient accepted")
	}
	if !IsPermanent(err) {
		t.Fatalf("550 recipient rejection should be permanent: %v", err)
	}
	if got := RejectedRecipient(err); got != "bad@example.com" {
		t.Fatalf("rejected recipient=%q, want bad@example.com (err=%v)", got, err)
	}
}

func TestSMTPIdleConnectionDiscardedAfterTTL(t *testing.T) {
	srv := startSMTPTestServer(t, smtpTestServerOptions{username: "mail-user", password: "mail-pass"})
	p := smtpClient(t, srv, "none", "mail-user", "mail-pass")
	p.cfg.IdleTimeout = 20 * time.Millisecond
	if _, err := p.Send(context.Background(), testMessage()); err != nil {
		t.Fatal(err)
	}
	commandsSeen(srv)
	time.Sleep(50 * time.Millisecond)
	if _, err := p.Send(context.Background(), testMessage()); err != nil {
		t.Fatal(err)
	}
	commands := commandsSeen(srv)
	if got := countPrefix(commands, "EHLO"); got != 1 {
		t.Fatalf("second send EHLO count=%d, want 1 fresh connection after idle TTL expiry: %#v", got, commands)
	}
}
