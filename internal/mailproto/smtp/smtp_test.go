package smtp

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
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/mailproto/sasl"
)

type captured struct {
	from string
	to   []string
	raw  string
}

type testBackend struct {
	mu          sync.Mutex
	msgs        []captured
	rejectNew   error
	failMail    error
	failData    error
	password    string
	mechs       []string
	hostnames   []string
	newSessions int
}

func (b *testBackend) NewSession(c *Conn) (Session, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.newSessions++
	b.hostnames = append(b.hostnames, c.Hostname())
	if b.rejectNew != nil {
		return nil, b.rejectNew
	}
	return &testSession{b: b, conn: c}, nil
}

func (b *testBackend) passwordValue() string {
	if b.password == "" {
		return "secret"
	}
	return b.password
}

type testSession struct {
	b    *testBackend
	conn *Conn
	from string
	to   []string
}

func (s *testSession) Mail(from string, _ *MailOptions) error {
	if s.b.failMail != nil {
		return s.b.failMail
	}
	s.from = from
	s.to = nil
	return nil
}

func (s *testSession) Rcpt(to string, _ *RcptOptions) error {
	s.to = append(s.to, to)
	return nil
}

func (s *testSession) Data(r io.Reader) error {
	raw, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if s.b.failData != nil {
		return s.b.failData
	}
	s.b.mu.Lock()
	s.b.msgs = append(s.b.msgs, captured{from: s.from, to: append([]string(nil), s.to...), raw: string(raw)})
	s.b.mu.Unlock()
	return nil
}

func (s *testSession) Reset() {
	s.from = ""
	s.to = nil
}

func (s *testSession) Logout() error { return nil }

func (s *testSession) AuthMechanisms() []string {
	if len(s.b.mechs) == 0 {
		return []string{sasl.Plain, sasl.Login}
	}
	return s.b.mechs
}

func (s *testSession) Auth(mech string) (sasl.Server, error) {
	check := func(user, pass string) error {
		if user == "" || pass != s.b.passwordValue() {
			return ErrAuthFailed
		}
		return nil
	}
	switch strings.ToUpper(mech) {
	case sasl.Plain:
		return sasl.NewPlainServer(func(_, user, pass string) error { return check(user, pass) }), nil
	case sasl.Login:
		return sasl.NewLoginServer(check), nil
	default:
		return nil, errors.New("unsupported mechanism")
	}
}

type testCert struct {
	server *tls.Config
	client *tls.Config
}

func makeTestCert(t *testing.T) testCert {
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
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert.Leaf)
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool = x509.NewCertPool()
	pool.AddCert(parsed)
	return testCert{
		server: &tls.Config{Certificates: []tls.Certificate{cert}},
		client: &tls.Config{RootCAs: pool},
	}
}

func startTestSMTP(t *testing.T, backend Backend, cert testCert, implicit bool, configure func(*Server)) string {
	t.Helper()
	srv := NewServer(backend)
	srv.Domain = "smtp.test"
	if implicit {
		srv.TLSConfig = cert.server
	}
	if configure != nil {
		configure(srv)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var serveLn net.Listener = ln
	if implicit {
		serveLn = tls.NewListener(ln, cert.server)
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(serveLn) }()
	t.Cleanup(func() {
		_ = srv.Close()
		select {
		case err := <-errc:
			if err != nil {
				t.Errorf("serve: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Error("server did not stop")
		}
	})
	return ln.Addr().String()
}

func TestServerClientStartTLSAuthAndDotStuffing(t *testing.T) {
	cert := makeTestCert(t)
	b := &testBackend{}
	addr := startTestSMTP(t, b, cert, false, func(s *Server) {
		s.TLSConfig = cert.server
	})
	client, err := Dial(context.Background(), addr, &DialOptions{
		Hostname:  "client.test",
		Timeout:   5 * time.Second,
		TLSConfig: cert.client,
	})
	if err != nil {
		t.Fatal(err)
	}
	ext := client.Extensions()
	for _, want := range []string{"PIPELINING", "8BITMIME", "SIZE", "AUTH"} {
		if _, ok := ext[want]; !ok {
			t.Fatalf("missing extension %s in %v", want, ext)
		}
	}
	if _, ok := ext["STARTTLS"]; ok {
		t.Fatalf("STARTTLS still advertised after TLS: %v", ext)
	}
	if err := client.Auth("app", "secret"); err != nil {
		t.Fatalf("auth plain: %v", err)
	}
	raw := "From: Alice <alice@example.com>\r\nTo: bob@example.net\r\nSubject: hi\r\n\r\nhello\r\n.line one\r\n..two\r\n"
	if err := client.Mail("alice@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := client.Rcpt("bob@example.net"); err != nil {
		t.Fatal(err)
	}
	w, err := client.Data()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(raw)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := client.Quit(); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.msgs) != 1 {
		t.Fatalf("captured %d messages", len(b.msgs))
	}
	if b.msgs[0].raw != raw {
		t.Fatalf("raw mismatch\n got: %q\nwant: %q", b.msgs[0].raw, raw)
	}
	if b.msgs[0].from != "alice@example.com" || len(b.msgs[0].to) != 1 || b.msgs[0].to[0] != "bob@example.net" {
		t.Fatalf("envelope: %+v", b.msgs[0])
	}
}

func TestServerClientAuthLoginAndImplicitTLS(t *testing.T) {
	cert := makeTestCert(t)
	b := &testBackend{}
	addr := startTestSMTP(t, b, cert, true, nil)
	client, err := Dial(context.Background(), addr, &DialOptions{
		Hostname:    "client.test",
		Timeout:     5 * time.Second,
		TLSConfig:   cert.client,
		ImplicitTLS: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if client.HasExtension("STARTTLS") {
		t.Fatalf("STARTTLS advertised on implicit TLS: %v", client.Extensions())
	}
	if !client.HasExtension("AUTH") {
		t.Fatalf("AUTH not advertised on implicit TLS: %v", client.Extensions())
	}
	if err := client.AuthMechanism("LOGIN", "app", "secret"); err != nil {
		t.Fatalf("auth login: %v", err)
	}
	if err := client.Noop(); err != nil {
		t.Fatal(err)
	}
	if err := client.Reset(); err != nil {
		t.Fatal(err)
	}
}

func TestServerAuthFailureAndSMTPErrorClassification(t *testing.T) {
	cert := makeTestCert(t)
	b := &testBackend{failMail: &SMTPError{Code: 550, EnhancedCode: EnhancedCode{5, 1, 1}, Message: "bad sender"}}
	addr := startTestSMTP(t, b, cert, false, func(s *Server) { s.TLSConfig = cert.server })
	client, err := Dial(context.Background(), addr, &DialOptions{Timeout: 5 * time.Second, TLSConfig: cert.client})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.Auth("app", "wrong"); err == nil || Code(err) != 535 || !IsPermanent(err) {
		t.Fatalf("bad auth err = %v", err)
	}
	// Clear backend failure before retrying auth.
	b.mu.Lock()
	b.password = "secret"
	b.mu.Unlock()
	if err := client.AuthMechanism("PLAIN", "app", "secret"); err != nil {
		t.Fatalf("auth retry: %v", err)
	}
	if err := client.Mail("alice@example.com"); err == nil || Code(err) != 550 || !IsPermanent(err) || IsTransient(err) {
		t.Fatalf("permanent mail error = %v", err)
	}
}

func TestServerSizeLimitAndNewSessionFailure(t *testing.T) {
	cert := makeTestCert(t)
	b := &testBackend{}
	addr := startTestSMTP(t, b, cert, false, func(s *Server) {
		s.TLSConfig = cert.server
		s.MaxMessageBytes = 32
	})
	client, err := Dial(context.Background(), addr, &DialOptions{Timeout: 5 * time.Second, TLSConfig: cert.client})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Auth("app", "secret"); err != nil {
		t.Fatal(err)
	}
	if err := client.Mail("a@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := client.Rcpt("b@example.net"); err != nil {
		t.Fatal(err)
	}
	w, err := client.Data()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(strings.Repeat("x", 64) + "\r\n"))
	err = w.Close()
	if err == nil || Code(err) != 552 || !IsPermanent(err) {
		t.Fatalf("oversize err = %v", err)
	}
	_ = client.Close()

	// NewSession failure surfaces as 451 on EHLO.
	b2 := &testBackend{rejectNew: errors.New("too many concurrent connections")}
	addr2 := startTestSMTP(t, b2, cert, false, nil)
	c2, err := Dial(context.Background(), addr2, &DialOptions{Timeout: 2 * time.Second})
	if err == nil || Code(err) != 451 {
		t.Fatalf("new session failure err = %v", err)
	}
	if c2 != nil {
		_ = c2.Close()
	}
}

func TestServerPipelining(t *testing.T) {
	cert := makeTestCert(t)
	b := &testBackend{}
	addr := startTestSMTP(t, b, cert, false, nil)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	r := bufio.NewReader(conn)
	readReply := func() string {
		var sb strings.Builder
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				t.Fatalf("read reply: %v", err)
			}
			sb.WriteString(line)
			if len(line) < 4 || line[3] == ' ' {
				return sb.String()
			}
		}
	}
	if got := readReply(); !strings.HasPrefix(got, "220") {
		t.Fatalf("greeting = %q", got)
	}
	// Pipeline EHLO, NOOP, QUIT in one write.
	if _, err := conn.Write([]byte("EHLO pipe.test\r\nNOOP\r\nQUIT\r\n")); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		reply := readReply()
		if !strings.HasPrefix(reply, "250") && !strings.HasPrefix(reply, "221") {
			t.Fatalf("reply %d = %q", i, reply)
		}
	}
}

func TestDialContextCancellationAndTimeout(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			// Never send a greeting; hold the connection until closed.
			go func(c net.Conn) {
				buf := make([]byte, 1)
				_, _ = c.Read(buf)
				_ = c.Close()
			}(c)
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(30*time.Millisecond, cancel)
	if _, err := Dial(ctx, ln.Addr().String(), &DialOptions{Timeout: time.Second}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled dial err = %v", err)
	}
	if _, err := Dial(context.Background(), ln.Addr().String(), &DialOptions{Timeout: 30 * time.Millisecond}); err == nil || !IsTransient(err) {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return
		}
		t.Fatalf("timeout dial err = %v", err)
	}
	_ = ln.Close()
	wg.Wait()
}

func TestRawAuthUsesBase64AndRejectsBeforeTLS(t *testing.T) {
	cert := makeTestCert(t)
	b := &testBackend{}
	addr := startTestSMTP(t, b, cert, false, func(s *Server) { s.TLSConfig = cert.server })
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	r := bufio.NewReader(conn)
	readCode := func() (int, string) {
		var all strings.Builder
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			all.WriteString(line)
			if len(line) < 4 || line[3] == ' ' {
				break
			}
		}
		n, err := strconv.Atoi(all.String()[:3])
		if err != nil {
			t.Fatal(err)
		}
		return n, all.String()
	}
	readCode()
	if _, err := conn.Write([]byte("EHLO raw.test\r\n")); err != nil {
		t.Fatal(err)
	}
	code, greeting := readCode()
	if code != 250 || strings.Contains(greeting, "AUTH") {
		t.Fatalf("plaintext EHLO = %q", greeting)
	}
	ir := base64.StdEncoding.EncodeToString([]byte("\x00app\x00secret"))
	if _, err := conn.Write([]byte("AUTH PLAIN " + ir + "\r\n")); err != nil {
		t.Fatal(err)
	}
	if code, _ := readCode(); code != 538 {
		t.Fatalf("AUTH before TLS code = %d, want 538", code)
	}
}

func TestCloseAndShutdownReturnPromptlyWithIdleConnection(t *testing.T) {
	cert := makeTestCert(t)
	b := &testBackend{}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(b)
	go func() { _ = srv.Serve(ln) }()
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	r := bufio.NewReader(conn)
	if line, err := r.ReadString('\n'); err != nil || !strings.HasPrefix(line, "220") {
		t.Fatalf("greeting = %q err=%v", line, err)
	}
	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- srv.Shutdown(context.Background()) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Shutdown did not close idle connection promptly")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("Shutdown took %s", elapsed)
	}
	// A second server: Close also returns promptly.
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv2 := NewServer(b)
	go func() { _ = srv2.Serve(ln2) }()
	c2, err := net.Dial("tcp", ln2.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	_ = c2.SetDeadline(time.Now().Add(time.Second))
	if line, err := bufio.NewReader(c2).ReadString('\n'); err != nil || !strings.HasPrefix(line, "220") {
		t.Fatalf("greeting2 = %q err=%v", line, err)
	}
	done2 := make(chan error, 1)
	go func() { done2 <- srv2.Close() }()
	select {
	case err := <-done2:
		if err != nil {
			t.Fatalf("close: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Close did not close idle connection promptly")
	}
	_ = cert
}

func TestServerReadTimeoutTrickle(t *testing.T) {
	cert := makeTestCert(t)
	b := &testBackend{}
	addr := startTestSMTP(t, b, cert, false, func(s *Server) {
		s.ReadTimeout = 60 * time.Millisecond
	})
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	r := bufio.NewReader(conn)
	if line, err := r.ReadString('\n'); err != nil || !strings.HasPrefix(line, "220") {
		t.Fatalf("greeting = %q err=%v", line, err)
	}
	// Trickle an unterminated command line with fragments slower than the timeout.
	for i := 0; i < 12; i++ {
		if _, err := conn.Write([]byte("E")); err != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	if _, err := r.ReadString('\n'); err == nil {
		t.Fatal("server accepted a trickled line past its read timeout")
	}
}

func TestServerRejectsSMTPSmugglingAndEHLOControlChars(t *testing.T) {
	b := &testBackend{}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(b)
	srv.Domain = "mx.test"
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	r := bufio.NewReader(conn)
	readResp := func() string {
		t.Helper()
		var out strings.Builder
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				t.Fatalf("readResp: %v", err)
			}
			out.WriteString(line)
			if len(line) < 4 || line[3] != '-' {
				return out.String()
			}
		}
	}
	_ = readResp() // 220

	// Embedded CR in EHLO must be rejected (no response injection).
	if _, err := conn.Write([]byte("EHLO evil\r250-INJECTED\r\n")); err != nil {
		t.Fatal(err)
	}
	if got := readResp(); !strings.HasPrefix(got, "501") {
		t.Fatalf("EHLO with embedded CR got %q, want 501", got)
	}

	if _, err := conn.Write([]byte("EHLO sender.test\r\n")); err != nil {
		t.Fatal(err)
	}
	if got := readResp(); !strings.HasPrefix(got, "250") {
		t.Fatalf("EHLO got %q", got)
	}
	if _, err := conn.Write([]byte("MAIL FROM:<alice@example.com>\r\n")); err != nil {
		t.Fatal(err)
	}
	if got := readResp(); !strings.HasPrefix(got, "250") {
		t.Fatalf("MAIL got %q", got)
	}
	if _, err := conn.Write([]byte("RCPT TO:<bob@example.net>\r\n")); err != nil {
		t.Fatal(err)
	}
	if got := readResp(); !strings.HasPrefix(got, "250") {
		t.Fatalf("RCPT got %q", got)
	}
	if _, err := conn.Write([]byte("DATA\r\n")); err != nil {
		t.Fatal(err)
	}
	if got := readResp(); !strings.HasPrefix(got, "354") {
		t.Fatalf("DATA got %q", got)
	}
	// Bare LF dot sequences must NOT terminate DATA; only CRLF.CRLF ends it.
	payload := "Subject: smuggle\r\n\r\nfirst\n.\nsecond\n.\r\nthird\r\n.\r\n"
	if _, err := conn.Write([]byte(payload)); err != nil {
		t.Fatal(err)
	}
	if got := readResp(); !strings.HasPrefix(got, "250") {
		t.Fatalf("DATA end got %q", got)
	}
	if _, err := conn.Write([]byte("QUIT\r\n")); err != nil {
		t.Fatal(err)
	}
	_ = readResp()

	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.msgs) != 1 {
		t.Fatalf("captured %d messages, want 1", len(b.msgs))
	}
	if !strings.Contains(b.msgs[0].raw, "third") || !strings.Contains(b.msgs[0].raw, "second") {
		t.Fatalf("bare LF dot terminated DATA prematurely: %q", b.msgs[0].raw)
	}
}

func TestClientReadReplyBoundsContinuationFlood(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		for i := 0; i < maxClientReplyLines+10; i++ {
			if _, err := conn.Write([]byte("220-flood line\r\n")); err != nil {
				return
			}
		}
	}()
	if _, err := Dial(context.Background(), ln.Addr().String(), &DialOptions{Timeout: 2 * time.Second}); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected reply-line flood rejection, got %v", err)
	}
}
