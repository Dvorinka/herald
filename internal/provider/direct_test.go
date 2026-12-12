package provider

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// --- fake MX resolver -------------------------------------------------

type fakeMXResolver struct {
	mx      map[string][]*net.MX
	mxErr   error
	hosts   map[string][]string
	hostErr error
}

func (f fakeMXResolver) LookupMX(_ context.Context, name string) ([]*net.MX, error) {
	if f.mxErr != nil {
		return nil, f.mxErr
	}
	if v, ok := f.mx[name]; ok {
		return v, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

func (f fakeMXResolver) LookupHost(_ context.Context, host string) ([]string, error) {
	if f.hostErr != nil {
		return nil, f.hostErr
	}
	if v, ok := f.hosts[host]; ok {
		return v, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

func notFound() error { return &net.DNSError{Err: "no such host", IsNotFound: true} }

// --- fake SMTP server -------------------------------------------------

type directFakeOptions struct {
	greeting      string // full greeting line; default "220 mx.test ESMTP"
	ehloCode      int    // EHLO reply code; default 250
	offerStartTLS bool
	certName      string
	mailReply     string
	rcptReply     string
	dataReply     string
}

type directFakeServer struct {
	addr string

	mu       sync.Mutex
	commands []string
	datas    []string
	conns    int

	opts    directFakeOptions
	cert    tls.Certificate
	rootCAs *x509.CertPool
	ln      net.Listener
}

func startDirectFake(t *testing.T, opts directFakeOptions) *directFakeServer {
	t.Helper()
	if opts.greeting == "" {
		opts.greeting = "220 mx.test ESMTP ready"
	}
	if opts.ehloCode == 0 {
		opts.ehloCode = 250
	}
	if opts.mailReply == "" {
		opts.mailReply = "250 OK"
	}
	if opts.rcptReply == "" {
		opts.rcptReply = "250 OK"
	}
	if opts.dataReply == "" {
		opts.dataReply = "250 Ok direct-id-1"
	}
	s := &directFakeServer{opts: opts}
	if opts.offerStartTLS {
		name := opts.certName
		if name == "" {
			name = "mx1.example.com"
		}
		cert, roots := testServerCertificate(t, name)
		s.cert = cert
		s.rootCAs = roots
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.ln = ln
	s.addr = ln.Addr().String()
	t.Cleanup(func() { _ = ln.Close() })
	go s.acceptLoop()
	return s
}

func (s *directFakeServer) acceptLoop() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns++
		s.mu.Unlock()
		go s.serve(conn)
	}
}

func (s *directFakeServer) serve(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	reader := bufio.NewReader(conn)
	write := func(line string) { _, _ = fmt.Fprintf(conn, "%s\r\n", line) }
	write(s.opts.greeting)
	tlsActive := false
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimSpace(line)
		s.mu.Lock()
		s.commands = append(s.commands, line)
		s.mu.Unlock()
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO"):
			if s.opts.ehloCode != 250 {
				write(fmt.Sprintf("%d EHLO refused", s.opts.ehloCode))
			} else if s.opts.offerStartTLS && !tlsActive {
				_, _ = fmt.Fprintf(conn, "250-mx.test\r\n250 STARTTLS\r\n")
			} else {
				write("250 mx.test")
			}
		case strings.HasPrefix(upper, "HELO"):
			write("250 mx.test")
		case upper == "STARTTLS":
			if !s.opts.offerStartTLS || tlsActive {
				write("502 STARTTLS unavailable")
				continue
			}
			write("220 Ready to start TLS")
			tlsConn := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{s.cert}, MinVersion: tls.VersionTLS12})
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			conn = tlsConn
			reader = bufio.NewReader(conn)
			tlsActive = true
		case strings.HasPrefix(upper, "MAIL FROM:"):
			write(s.opts.mailReply)
		case strings.HasPrefix(upper, "RCPT TO:"):
			write(s.opts.rcptReply)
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
			s.mu.Lock()
			s.datas = append(s.datas, body.String())
			s.mu.Unlock()
			write(s.opts.dataReply)
		case upper == "QUIT":
			write("221 Bye")
			return
		default:
			write("502 unsupported")
		}
	}
}

func (s *directFakeServer) snapshot() ([]string, []string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.commands...), append([]string{}, s.datas...), s.conns
}

func (s *directFakeServer) waitFor(t *testing.T, what string, pred func([]string) bool) []string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cmds, _, _ := s.snapshot()
		if pred(cmds) {
			return cmds
		}
		time.Sleep(5 * time.Millisecond)
	}
	cmds, _, _ := s.snapshot()
	t.Fatalf("timed out waiting for %s; commands so far: %#v", what, cmds)
	return nil
}

// directClient builds a Direct whose dialer maps MX hostnames to fake
// server addresses (and refuses unmapped hosts). It records every dial
// address so tests can assert MX preference order.
func directClient(t *testing.T, routes map[string]string, res MXResolver, mutate func(*DirectConfig)) (*Direct, *[]string) {
	t.Helper()
	var dialed []string
	cfg := DirectConfig{
		HELO:     "mail.example.com",
		Resolver: res,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialed = append(dialed, addr)
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			target, ok := routes[host]
			if !ok {
				return nil, fmt.Errorf("dial tcp %s: connect: connection refused", addr)
			}
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, target)
		},
	}
	if mutate != nil {
		mutate(&cfg)
	}
	d, err := NewDirect(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return d, &dialed
}

func directMessage() Message {
	return Message{
		ID:   "em_direct1",
		From: "bounce+em_direct1+user@example.com@bounce.example.com",
		To:   []string{"user@example.com"},
		Raw: []byte("DKIM-Signature: v=1; a=rsa-sha256; d=example.com; s=herald; b=abc\r\n" +
			"From: sender@example.com\r\nTo: user@example.com\r\nSubject: direct wire test\r\n\r\nbody\r\n"),
	}
}

func TestDirectSendViaMXWithVERPAndDKIM(t *testing.T) {
	srv := startDirectFake(t, directFakeOptions{})
	res := fakeMXResolver{mx: map[string][]*net.MX{
		"example.com": {{Pref: 10, Host: "mx1.example.com."}, {Pref: 20, Host: "mx2.example.com."}},
	}}
	d, dialed := directClient(t, map[string]string{"mx1.example.com": srv.addr}, res, nil)

	id, err := d.Send(context.Background(), directMessage())
	if err != nil {
		t.Fatal(err)
	}
	if id != "direct-id-1" {
		t.Fatalf("provider id %q, want direct-id-1", id)
	}
	if len(*dialed) != 1 || (*dialed)[0] != "mx1.example.com:25" {
		t.Fatalf("dialed %#v, want only mx1.example.com:25 (port 25, preference order)", *dialed)
	}
	cmds := srv.waitFor(t, "MAIL FROM", func(c []string) bool { return countPrefix(c, "MAIL FROM:") == 1 })
	joined := strings.Join(cmds, "\n")
	if !strings.Contains(joined, "EHLO mail.example.com") {
		t.Fatalf("EHLO with configured HELO missing: %#v", cmds)
	}
	if !strings.Contains(joined, "MAIL FROM:<bounce+em_direct1+user@example.com@bounce.example.com>") {
		t.Fatalf("VERP MAIL FROM missing: %#v", cmds)
	}
	if !strings.Contains(joined, "RCPT TO:<user@example.com>") {
		t.Fatalf("RCPT missing: %#v", cmds)
	}
	_, datas, _ := srv.snapshot()
	if len(datas) != 1 || !strings.Contains(datas[0], "DKIM-Signature:") || !strings.Contains(datas[0], "Subject: direct wire test") {
		t.Fatalf("DATA capture wrong: %#v", datas)
	}
}

func TestDirectMXPriorityFallsThroughToNextHost(t *testing.T) {
	srv := startDirectFake(t, directFakeOptions{})
	// Deliberately unordered: preference order must win, and the dead
	// first host (connection refused) must fall through to the second.
	res := fakeMXResolver{mx: map[string][]*net.MX{
		"example.com": {{Pref: 20, Host: "mx2.example.com."}, {Pref: 10, Host: "mxdead.example.com."}},
	}}
	d, dialed := directClient(t, map[string]string{"mx2.example.com": srv.addr}, res, nil)

	if _, err := d.Send(context.Background(), directMessage()); err != nil {
		t.Fatal(err)
	}
	want := []string{"mxdead.example.com:25", "mx2.example.com:25"}
	if fmt.Sprint(*dialed) != fmt.Sprint(want) {
		t.Fatalf("dial order %#v, want %#v", *dialed, want)
	}
}

func TestDirectAFallbackWhenNoMX(t *testing.T) {
	srv := startDirectFake(t, directFakeOptions{})
	res := fakeMXResolver{hosts: map[string][]string{"example.com": {"127.0.0.1"}}}
	d, dialed := directClient(t, map[string]string{"127.0.0.1": srv.addr}, res, nil)

	if _, err := d.Send(context.Background(), directMessage()); err != nil {
		t.Fatal(err)
	}
	if len(*dialed) != 1 || (*dialed)[0] != "127.0.0.1:25" {
		t.Fatalf("dialed %#v, want A fallback 127.0.0.1:25", *dialed)
	}
}

func TestDirectNoMXNoAddressIsPermanent(t *testing.T) {
	res := fakeMXResolver{}
	d, _ := directClient(t, nil, res, nil)
	_, err := d.Send(context.Background(), directMessage())
	if err == nil || !IsPermanent(err) {
		t.Fatalf("want permanent, got %v", err)
	}
	if !strings.Contains(err.Error(), "no MX or A/AAAA") {
		t.Fatalf("error should name the cause: %v", err)
	}
}

func TestDirectNullMXIsPermanent(t *testing.T) {
	res := fakeMXResolver{mx: map[string][]*net.MX{"example.com": {{Pref: 0, Host: "."}}}}
	d, _ := directClient(t, nil, res, nil)
	_, err := d.Send(context.Background(), directMessage())
	if err == nil || !IsPermanent(err) || !strings.Contains(err.Error(), "null MX") {
		t.Fatalf("want permanent null-MX error, got %v", err)
	}
}

func TestDirectResolverOutageIsTransient(t *testing.T) {
	res := fakeMXResolver{mxErr: errors.New("dial udp: i/o timeout")}
	d, _ := directClient(t, nil, res, nil)
	_, err := d.Send(context.Background(), directMessage())
	if err == nil || !IsTransient(err) {
		t.Fatalf("want transient, got %v", err)
	}
}

func TestDirectErrorClassification(t *testing.T) {
	newClient := func(t *testing.T, opts directFakeOptions) (*Direct, *directFakeServer) {
		t.Helper()
		srv := startDirectFake(t, opts)
		res := fakeMXResolver{mx: map[string][]*net.MX{"example.com": {{Pref: 10, Host: "mx1.example.com."}}}}
		d, _ := directClient(t, map[string]string{"mx1.example.com": srv.addr}, res, nil)
		return d, srv
	}
	cases := []struct {
		name        string
		opts        directFakeOptions
		transient   bool
		recipient   string
		wantErrPart string
	}{
		{name: "rcpt 550 is permanent with recipient", opts: directFakeOptions{rcptReply: "550 5.1.1 no such user"}, recipient: "user@example.com", wantErrPart: "550"},
		{name: "rcpt 452 is transient", opts: directFakeOptions{rcptReply: "452 4.2.2 mailbox full, retry"}, transient: true, wantErrPart: "452"},
		{name: "mail 550 is permanent", opts: directFakeOptions{mailReply: "550 5.7.1 sender rejected"}, wantErrPart: "550"},
		{name: "data 550 is permanent", opts: directFakeOptions{dataReply: "550 5.7.26 message rejected"}, wantErrPart: "550"},
		{name: "data 451 is transient", opts: directFakeOptions{dataReply: "451 4.3.0 try again later"}, transient: true, wantErrPart: "451"},
		{name: "greeting 554 alone is transient", opts: directFakeOptions{greeting: "554 mx.test refuses to talk"}, transient: true, wantErrPart: "554"},
		{name: "greeting 421 is transient", opts: directFakeOptions{greeting: "421 4.7.0 too busy"}, transient: true, wantErrPart: "421"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, _ := newClient(t, tc.opts)
			_, err := d.Send(context.Background(), directMessage())
			if err == nil {
				t.Fatal("want error, got success")
			}
			if tc.transient && !IsTransient(err) {
				t.Fatalf("want transient, got %v", err)
			}
			if !tc.transient && !IsPermanent(err) {
				t.Fatalf("want permanent, got %v", err)
			}
			if got := RejectedRecipient(err); got != tc.recipient {
				t.Fatalf("rejected recipient %q, want %q (err %v)", got, tc.recipient, err)
			}
			if !strings.Contains(err.Error(), tc.wantErrPart) {
				t.Fatalf("error %v does not mention %q", err, tc.wantErrPart)
			}
		})
	}
}

func TestDirectGreetingRefusedFallsThroughToNextMX(t *testing.T) {
	bad := startDirectFake(t, directFakeOptions{greeting: "554 mx.test go away"})
	good := startDirectFake(t, directFakeOptions{})
	res := fakeMXResolver{mx: map[string][]*net.MX{
		"example.com": {{Pref: 10, Host: "mx1.example.com."}, {Pref: 20, Host: "mx2.example.com."}},
	}}
	d, _ := directClient(t, map[string]string{"mx1.example.com": bad.addr, "mx2.example.com": good.addr}, res, nil)

	id, err := d.Send(context.Background(), directMessage())
	if err != nil {
		t.Fatal(err)
	}
	if id != "direct-id-1" {
		t.Fatalf("id %q", id)
	}
	if _, _, conns := good.snapshot(); conns != 1 {
		t.Fatalf("good MX connections %d, want 1", conns)
	}
}

func TestDirectEHLO5xxFallsBackToHELO(t *testing.T) {
	srv := startDirectFake(t, directFakeOptions{ehloCode: 500})
	res := fakeMXResolver{mx: map[string][]*net.MX{"example.com": {{Pref: 10, Host: "mx1.example.com."}}}}
	d, _ := directClient(t, map[string]string{"mx1.example.com": srv.addr}, res, nil)

	if _, err := d.Send(context.Background(), directMessage()); err != nil {
		t.Fatal(err)
	}
	cmds := srv.waitFor(t, "HELO", func(c []string) bool { return countPrefix(c, "HELO ") == 1 })
	if !strings.Contains(strings.Join(cmds, "\n"), "HELO mail.example.com") {
		t.Fatalf("HELO fallback missing: %#v", cmds)
	}
}

func TestDirectGroupsRecipientsByDomainIntoOwnSessions(t *testing.T) {
	ex := startDirectFake(t, directFakeOptions{dataReply: "250 Ok ex-id"})
	netSrv := startDirectFake(t, directFakeOptions{dataReply: "250 Ok net-id"})
	res := fakeMXResolver{mx: map[string][]*net.MX{
		"example.com": {{Pref: 10, Host: "mx1.example.com."}},
		"other.net":   {{Pref: 10, Host: "mx1.other.net."}},
	}}
	d, _ := directClient(t, map[string]string{"mx1.example.com": ex.addr, "mx1.other.net": netSrv.addr}, res, nil)

	msg := directMessage()
	msg.To = []string{"a@example.com", "b@example.com"}
	msg.CC = []string{"c@other.net"}
	id, err := d.Send(context.Background(), msg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(id, "ex-id") || !strings.Contains(id, "net-id") {
		t.Fatalf("id %q should carry both acceptances", id)
	}
	exCmds := ex.waitFor(t, "example.com session", func(c []string) bool { return countPrefix(c, "RCPT TO:") == 2 })
	if countPrefix(exCmds, "MAIL FROM:") != 1 {
		t.Fatalf("example.com MAIL FROM count wrong: %#v", exCmds)
	}
	netCmds := netSrv.waitFor(t, "other.net session", func(c []string) bool { return countPrefix(c, "RCPT TO:") == 1 })
	joined := strings.Join(netCmds, "\n")
	if !strings.Contains(joined, "RCPT TO:<c@other.net>") || strings.Contains(joined, "RCPT TO:<a@example.com>") || strings.Contains(joined, "RCPT TO:<b@example.com>") {
		t.Fatalf("other.net session wrong: %#v", netCmds)
	}
	if _, _, conns := ex.snapshot(); conns != 1 {
		t.Fatalf("example.com connections %d, want 1 shared session", conns)
	}
}

func TestDirectSTARTTLSVerifiesMXHostname(t *testing.T) {
	srv := startDirectFake(t, directFakeOptions{offerStartTLS: true, certName: "mx1.example.com"})
	res := fakeMXResolver{mx: map[string][]*net.MX{"example.com": {{Pref: 10, Host: "mx1.example.com."}}}}
	d, _ := directClient(t, map[string]string{"mx1.example.com": srv.addr}, res, func(cfg *DirectConfig) {
		cfg.rootCAs = srv.rootCAs
	})
	if _, err := d.Send(context.Background(), directMessage()); err != nil {
		t.Fatal(err)
	}
	cmds := srv.waitFor(t, "STARTTLS", func(c []string) bool { return indexCommand(c, "STARTTLS") >= 0 })
	starttls := indexCommand(cmds, "STARTTLS")
	mail := -1
	for i, c := range cmds {
		if strings.HasPrefix(strings.ToUpper(c), "MAIL FROM:") {
			mail = i
			break
		}
	}
	if starttls < 0 || mail < 0 || starttls > mail {
		t.Fatalf("STARTTLS must precede MAIL FROM: %#v", cmds)
	}
}

func TestDirectSTARTTLSRejectsWrongHostnameCertificate(t *testing.T) {
	srv := startDirectFake(t, directFakeOptions{offerStartTLS: true, certName: "other.example.com"})
	res := fakeMXResolver{mx: map[string][]*net.MX{"example.com": {{Pref: 10, Host: "mx1.example.com."}}}}
	d, _ := directClient(t, map[string]string{"mx1.example.com": srv.addr}, res, func(cfg *DirectConfig) {
		cfg.rootCAs = srv.rootCAs // correct CA, wrong hostname in the cert name
	})
	_, err := d.Send(context.Background(), directMessage())
	if err == nil || !IsTransient(err) {
		t.Fatalf("want transient TLS failure, got %v", err)
	}
	cmds, _, _ := srv.snapshot()
	if countPrefix(cmds, "MAIL FROM:") != 0 {
		t.Fatalf("mail handed off after certificate failure: %#v", cmds)
	}
}

func TestDirectTestConnectionProbesWithoutMail(t *testing.T) {
	srv := startDirectFake(t, directFakeOptions{})
	res := fakeMXResolver{mx: map[string][]*net.MX{"probe.example.com": {{Pref: 10, Host: "mx1.example.com."}}}}
	d, _ := directClient(t, map[string]string{"mx1.example.com": srv.addr}, res, func(cfg *DirectConfig) {
		cfg.ProbeDomain = "probe.example.com"
	})
	if err := d.TestConnection(context.Background()); err != nil {
		t.Fatal(err)
	}
	cmds := srv.waitFor(t, "EHLO", func(c []string) bool { return countPrefix(c, "EHLO") == 1 })
	if countPrefix(cmds, "MAIL FROM:") != 0 || countPrefix(cmds, "DATA") != 0 {
		t.Fatalf("probe sent mail commands: %#v", cmds)
	}
}

func TestNewDirectDefaults(t *testing.T) {
	d, err := NewDirect(DirectConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if d.cfg.Port != 25 || d.cfg.HELO != "localhost" || d.cfg.ProbeDomain != "gmail.com" {
		t.Fatalf("defaults wrong: %#v", d.cfg)
	}
	if _, err := NewDirect(DirectConfig{Port: 70000}); err == nil {
		t.Fatal("invalid port accepted")
	}
}
