package provider

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Dvorinka/herald/internal/pqc"
)

type SMTPConfig struct {
	Host     string
	Port     int
	Username string
	Password string
	Security string // starttls | tls | none
	HELO     string

	// AuthMethod optionally pins the SASL mechanism: "", "auto", "plain",
	// "login", "cram-md5" or "xoauth2" (case-insensitive). "" is the
	// historical behavior: PLAIN, or the advertised LOGIN/CRAM-MD5 when
	// the server does not offer PLAIN — except that a configured
	// OAuthTokenSource with advertised XOAUTH2 takes preference.
	AuthMethod string
	// OAuthTokenSource mints XOAUTH2 access tokens (see
	// internal/oauth2token). Required for AuthMethod "xoauth2".
	OAuthTokenSource func(context.Context) (string, error)
	// IdleTimeout discards pooled connections idle longer than this
	// instead of sending on a possibly dead socket. Zero defaults to
	// 60s in NewSMTP.
	IdleTimeout time.Duration

	// DialContext dials the SMTP relay. Nil uses a net.Dialer with a 10s
	// timeout; tenant-configured providers supply netguard.Guard.DialContext.
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)

	rootCAs *x509.CertPool
}

const (
	// maxSMTPReplyLineBytes caps a single SMTP reply line read from a remote
	// peer so a malicious server cannot force unbounded allocations.
	maxSMTPReplyLineBytes = 16 << 10
	// maxSMTPReplyLines caps continuation lines per SMTP reply.
	maxSMTPReplyLines = 64
)

// defaultSMTPIdleTimeout bounds pooled-connection reuse when
// SMTPConfig.IdleTimeout is unset.
const defaultSMTPIdleTimeout = 60 * time.Second

// smtpPoolSize bounds idle pooled connections per SMTP provider. The
// outbox delivers concurrently (pool of 8), so a handful of warm
// connections covers it without holding sockets open indefinitely.
const smtpPoolSize = 8

type SMTP struct {
	name   string
	cfg    SMTPConfig
	idle   chan *smtpConn
	closed atomic.Bool
}

// Close drains and closes every idle pooled connection. Idempotent;
// connections released after Close are closed by release instead of
// pooling, so a send racing eviction of this adapter completes on a
// fresh dial and its socket is retired on release.
func (s *SMTP) Close() error {
	if !s.closed.CompareAndSwap(false, true) || s.idle == nil {
		return nil
	}
	for {
		select {
		case c := <-s.idle:
			c.close()
		default:
			return nil
		}
	}
}

func NewSMTP(name string, cfg SMTPConfig) (*SMTP, error) {
	if cfg.Host == "" {
		return nil, fmt.Errorf("smtp host is not configured")
	}
	if cfg.Port == 0 {
		cfg.Port = 587
	}
	if cfg.Security == "" {
		cfg.Security = "starttls"
	}
	if cfg.Security != "starttls" && cfg.Security != "tls" && cfg.Security != "none" {
		return nil, fmt.Errorf("smtp security must be starttls, tls or none")
	}
	if cfg.HELO == "" {
		cfg.HELO = "localhost"
	}
	cfg.AuthMethod = strings.ToLower(strings.TrimSpace(cfg.AuthMethod))
	switch cfg.AuthMethod {
	case "", "auto", "plain", "login", "cram-md5", "xoauth2":
	default:
		return nil, fmt.Errorf("smtp auth method %q must be auto, plain, login, cram-md5 or xoauth2", cfg.AuthMethod)
	}
	if cfg.IdleTimeout == 0 {
		cfg.IdleTimeout = defaultSMTPIdleTimeout
	}
	if cfg.IdleTimeout < 0 {
		return nil, fmt.Errorf("smtp idle timeout must not be negative")
	}
	return &SMTP{name: name, cfg: cfg, idle: make(chan *smtpConn, smtpPoolSize)}, nil
}

func (s *SMTP) Name() string { return s.name }

func (s *SMTP) Send(ctx context.Context, msg Message) (string, error) {
	c, err := s.acquire(ctx)
	if err != nil {
		return "", err
	}
	// Any failure leaves the session in an unknown state (partial
	// MAIL/RCPT/DATA), so the connection is closed, never pooled. Only a
	// DATA completed with a 250 returns the connection to the pool,
	// where the next Send starts a fresh MAIL transaction on it,
	// skipping dial/EHLO/STARTTLS/AUTH per message.
	fail := func(err error) (string, error) {
		c.close()
		return "", err
	}
	recipients := append(append(append([]string{}, msg.To...), msg.CC...), msg.BCC...)
	if c.pipelining {
		if err := c.mailAndRcptsPipelined(msg.From, recipients); err != nil {
			return fail(err)
		}
	} else {
		if err := c.mail(msg.From); err != nil {
			return fail(err)
		}
		for _, rcpt := range recipients {
			if err := c.rcpt(rcpt); err != nil {
				return fail(err)
			}
		}
	}
	id, err := c.data(msg.Raw)
	if err != nil {
		return fail(err)
	}
	s.release(c)
	return id, nil
}

// acquire returns a pooled connection when one is idle, else a fresh
// one. A pooled connection gets a fresh deadline; if the server has
// already dropped it, the first command fails and the caller closes
// it — the send is classified transient and retried on a new
// connection, exactly as a dial failure is today.
func (s *SMTP) acquire(ctx context.Context) (*smtpConn, error) {
	for s.idle != nil {
		select {
		case c := <-s.idle:
			if s.cfg.IdleTimeout > 0 && !c.lastUsed.IsZero() && time.Since(c.lastUsed) > s.cfg.IdleTimeout {
				// Stale pooled socket: discard instead of sending on a
				// connection the server may already have dropped. The
				// short deadline keeps the QUIT write from hanging.
				_ = c.conn.SetDeadline(time.Now().Add(200 * time.Millisecond))
				c.close()
				continue
			}
			_ = c.conn.SetDeadline(time.Now().Add(30 * time.Second))
			return c, nil
		default:
			return s.connect(ctx)
		}
	}
	return s.connect(ctx)
}

func (s *SMTP) release(c *smtpConn) {
	c.lastUsed = time.Now()
	if s.idle == nil || s.closed.Load() {
		c.close()
		return
	}
	select {
	case s.idle <- c:
	default:
		c.close()
	}
}

// TestConnection runs the same connect path Send uses (dial, greeting,
// EHLO, TLS per security, AUTH PLAIN when a username is set) and then
// quits without MAIL, RCPT or DATA: no mail is sent.
func (s *SMTP) TestConnection(ctx context.Context) error {
	c, err := s.connect(ctx)
	if err != nil {
		return err
	}
	c.close()
	return nil
}

type smtpConn struct {
	conn net.Conn
	tp   *textproto.Conn
	cfg  SMTPConfig
	// authMechs and pipelining are parsed from the most recent EHLO reply.
	authMechs  map[string]bool
	pipelining bool
	lastUsed   time.Time
}

func (s *SMTP) connect(ctx context.Context) (*smtpConn, error) {
	addr := net.JoinHostPort(s.cfg.Host, fmt.Sprint(s.cfg.Port))
	dial := s.cfg.DialContext
	if dial == nil {
		d := net.Dialer{Timeout: 10 * time.Second}
		dial = d.DialContext
	}
	raw, err := dial(ctx, "tcp", addr)
	if err != nil {
		return nil, Transient(fmt.Errorf("connect smtp: %w", err))
	}
	c := &smtpConn{conn: raw, tp: textproto.NewConn(raw), cfg: s.cfg}
	_ = c.conn.SetDeadline(time.Now().Add(30 * time.Second))
	if s.cfg.Security == "tls" {
		if err := c.wrapTLS(); err != nil {
			c.close()
			return nil, err
		}
	}
	if err := c.expect(220); err != nil {
		c.close()
		return nil, err
	}
	if err := c.ehlo(); err != nil {
		c.close()
		return nil, err
	}
	if s.cfg.Security == "starttls" {
		if err := c.cmdExpect(220, "STARTTLS"); err != nil {
			c.close()
			return nil, err
		}
		if err := c.wrapTLS(); err != nil {
			c.close()
			return nil, err
		}
		if err := c.ehlo(); err != nil {
			c.close()
			return nil, err
		}
	}
	if err := c.authenticate(ctx); err != nil {
		c.close()
		return nil, err
	}
	c.lastUsed = time.Now()
	return c, nil
}

func (c *smtpConn) wrapTLS() error {
	t := tls.Client(c.conn, pqc.ClientTLSConfig("", &tls.Config{ServerName: c.cfg.Host, MinVersion: tls.VersionTLS12, RootCAs: c.cfg.rootCAs}))
	if err := t.Handshake(); err != nil {
		return Transient(fmt.Errorf("smtp tls: %w", err))
	}
	pqc.RecordHandshake(t.ConnectionState())
	c.conn = t
	c.tp = textproto.NewConn(t)
	_ = c.conn.SetDeadline(time.Now().Add(30 * time.Second))
	return nil
}

func (c *smtpConn) close() {
	_ = c.tp.PrintfLine("QUIT")
	_ = c.conn.Close()
}

func readBoundedSMTPLine(br *bufio.Reader, max int) (string, error) {
	var buf []byte
	for {
		frag, err := br.ReadSlice('\n')
		if len(buf)+len(frag) > max {
			return "", fmt.Errorf("smtp reply line exceeds %d bytes", max)
		}
		buf = append(buf, frag...)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			if err == io.EOF && len(buf) > 0 {
				break
			}
			return "", err
		}
		break
	}
	s := string(buf)
	s = strings.TrimSuffix(s, "\n")
	s = strings.TrimSuffix(s, "\r")
	return s, nil
}

func readBoundedSMTPResponse(br *bufio.Reader, want int) (int, string, error) {
	var texts []string
	var expectCode int
	for i := 0; i < maxSMTPReplyLines; i++ {
		line, err := readBoundedSMTPLine(br, maxSMTPReplyLineBytes)
		if err != nil {
			return 0, "", err
		}
		if len(line) < 3 {
			return 0, "", fmt.Errorf("smtp malformed reply %q", line)
		}
		code, convErr := strconv.Atoi(line[:3])
		if convErr != nil {
			return 0, "", fmt.Errorf("smtp malformed reply %q", line)
		}
		if i == 0 {
			expectCode = code
		} else if code != expectCode {
			return 0, "", fmt.Errorf("smtp mismatched continuation code %d (want %d)", code, expectCode)
		}
		sep, text := byte(' '), ""
		if len(line) > 3 {
			sep = line[3]
			text = line[4:]
			if sep != '-' && sep != ' ' {
				text = line[3:]
				sep = ' '
			}
		}
		texts = append(texts, text)
		if sep != '-' {
			msg := strings.Join(texts, "\n")
			if want != 0 && code != want {
				return code, msg, fmt.Errorf("%d %s", code, msg)
			}
			return code, msg, nil
		}
	}
	return 0, "", fmt.Errorf("smtp reply exceeds %d lines", maxSMTPReplyLines)
}

func (c *smtpConn) expect(want int) error {
	code, msg, err := readBoundedSMTPResponse(c.tp.R, want)
	if err != nil {
		if code == 0 {
			return Transient(fmt.Errorf("smtp read: %w", err))
		}
		return classifySMTP(code, msg)
	}
	return nil
}

func (c *smtpConn) cmdExpect(want int, command string) error {
	if err := c.tp.PrintfLine("%s", command); err != nil {
		return Transient(fmt.Errorf("smtp write: %w", err))
	}
	return c.expect(want)
}

// ehlo sends EHLO and records the advertised extensions (AUTH mechanisms
// and PIPELINING) for authenticate and the pipelined envelope path.
func (c *smtpConn) ehlo() error {
	if err := c.tp.PrintfLine("EHLO %s", c.cfg.HELO); err != nil {
		return Transient(fmt.Errorf("smtp write: %w", err))
	}
	c.authMechs = map[string]bool{}
	c.pipelining = false
	for i := 0; i < maxSMTPReplyLines; i++ {
		code, sep, text, err := c.readReplyLine()
		if err != nil {
			return err
		}
		fields := strings.Fields(strings.ToUpper(text))
		if len(fields) > 0 {
			switch fields[0] {
			case "AUTH":
				for _, mech := range fields[1:] {
					c.authMechs[mech] = true
				}
			case "PIPELINING":
				c.pipelining = true
			}
		}
		if sep != '-' {
			if code != 250 {
				return classifySMTP(code, text)
			}
			return nil
		}
	}
	return Transient(fmt.Errorf("smtp read: EHLO reply exceeds %d lines", maxSMTPReplyLines))
}

// readReplyLine reads one (possibly continuation) reply line and returns
// its code, separator ('-' for more lines, ' ' at the end) and text.
func (c *smtpConn) readReplyLine() (int, byte, string, error) {
	line, err := readBoundedSMTPLine(c.tp.R, maxSMTPReplyLineBytes)
	if err != nil {
		return 0, 0, "", Transient(fmt.Errorf("smtp read: %w", err))
	}
	if len(line) < 3 {
		return 0, 0, "", Transient(fmt.Errorf("smtp malformed reply %q", line))
	}
	code, convErr := strconv.Atoi(line[:3])
	if convErr != nil {
		return 0, 0, "", Transient(fmt.Errorf("smtp malformed reply %q", line))
	}
	sep, text := byte(' '), ""
	if len(line) > 3 {
		sep = line[3]
		text = line[4:]
		if sep != '-' && sep != ' ' {
			// A bare "250text" line: treat the rest as the message.
			text = line[3:]
			sep = ' '
		}
	}
	return code, sep, text, nil
}

// readReply reads one full SMTP reply, joining continuation lines.
func (c *smtpConn) readReply() (int, string, error) {
	var texts []string
	for i := 0; i < maxSMTPReplyLines; i++ {
		code, sep, text, err := c.readReplyLine()
		if err != nil {
			return 0, "", err
		}
		texts = append(texts, text)
		if sep != '-' {
			return code, strings.Join(texts, " "), nil
		}
	}
	return 0, "", Transient(fmt.Errorf("smtp read: reply exceeds %d lines", maxSMTPReplyLines))
}

// authenticate runs the SASL mechanism selected by SMTPConfig.AuthMethod
// (see its docs). With no credentials configured it is a no-op. The
// historical fallback — attempt PLAIN when the server advertises nothing
// — keeps servers that answer EHLO without an AUTH line working.
func (c *smtpConn) authenticate(ctx context.Context) error {
	method := c.cfg.AuthMethod
	if c.cfg.Username == "" && c.cfg.OAuthTokenSource == nil {
		return nil
	}
	if method == "" || method == "auto" {
		switch {
		case c.cfg.OAuthTokenSource != nil && c.authMechs["XOAUTH2"]:
			method = "xoauth2"
		case c.authMechs["PLAIN"]:
			method = "plain"
		case c.authMechs["LOGIN"]:
			method = "login"
		case c.authMechs["CRAM-MD5"]:
			method = "cram-md5"
		default:
			method = "plain"
		}
	}
	switch method {
	case "plain":
		auth := base64.StdEncoding.EncodeToString([]byte("\x00" + c.cfg.Username + "\x00" + c.cfg.Password))
		return c.cmdExpect(235, "AUTH PLAIN "+auth)
	case "login":
		if err := c.cmdExpect(334, "AUTH LOGIN"); err != nil {
			return err
		}
		if err := c.cmdExpect(334, base64.StdEncoding.EncodeToString([]byte(c.cfg.Username))); err != nil {
			return err
		}
		return c.cmdExpect(235, base64.StdEncoding.EncodeToString([]byte(c.cfg.Password)))
	case "cram-md5":
		if err := c.tp.PrintfLine("AUTH CRAM-MD5"); err != nil {
			return Transient(fmt.Errorf("smtp write: %w", err))
		}
		code, challenge, err := c.readReply()
		if err != nil {
			return err
		}
		if code != 334 {
			return classifySMTP(code, challenge)
		}
		rawChallenge, err := base64.StdEncoding.DecodeString(strings.TrimSpace(challenge))
		if err != nil {
			return Transient(fmt.Errorf("smtp cram-md5 challenge: %w", err))
		}
		mac := hmac.New(md5.New, []byte(c.cfg.Password))
		_, _ = mac.Write(rawChallenge)
		response := c.cfg.Username + " " + hex.EncodeToString(mac.Sum(nil))
		return c.cmdExpect(235, base64.StdEncoding.EncodeToString([]byte(response)))
	case "xoauth2":
		if c.cfg.OAuthTokenSource == nil {
			return Permanent(fmt.Errorf("smtp xoauth2 auth requires an OAuth token source"))
		}
		token, err := c.cfg.OAuthTokenSource(ctx)
		if err != nil {
			return Transient(fmt.Errorf("smtp xoauth2 token: %w", err))
		}
		payload := base64.StdEncoding.EncodeToString([]byte("user=" + c.cfg.Username + "\x01auth=Bearer " + token + "\x01\x01"))
		return c.cmdExpect(235, "AUTH XOAUTH2 "+payload)
	default:
		return Permanent(fmt.Errorf("smtp auth method %q is not supported", method))
	}
}

// mailAndRcptsPipelined (RFC 2920) writes MAIL FROM and every RCPT TO
// before reading any reply, then reads the replies in strict order so
// the per-recipient permanent/transient classification matches the
// sequential path exactly.
func (c *smtpConn) mailAndRcptsPipelined(from string, rcpts []string) error {
	if from == "" {
		return Permanent(fmt.Errorf("empty envelope sender"))
	}
	if err := c.tp.PrintfLine("MAIL FROM:<%s>", from); err != nil {
		return Transient(fmt.Errorf("smtp write: %w", err))
	}
	for _, rcpt := range rcpts {
		if err := c.tp.PrintfLine("RCPT TO:<%s>", rcpt); err != nil {
			return Transient(fmt.Errorf("smtp write: %w", err))
		}
	}
	code, msg, err := c.readReply()
	if err != nil {
		return err
	}
	if code != 250 {
		return classifySMTP(code, msg)
	}
	for _, rcpt := range rcpts {
		code, msg, err := c.readReply()
		if err != nil {
			return err
		}
		if code != 250 {
			rerr := classifySMTP(code, msg)
			if IsPermanent(rerr) {
				return withRecipient(rerr, rcpt)
			}
			return rerr
		}
	}
	return nil
}

func (c *smtpConn) mail(from string) error {
	if from == "" {
		return Permanent(fmt.Errorf("empty envelope sender"))
	}
	return c.cmdExpect(250, fmt.Sprintf("MAIL FROM:<%s>", from))
}

func (c *smtpConn) rcpt(to string) error {
	err := c.cmdExpect(250, fmt.Sprintf("RCPT TO:<%s>", to))
	if err != nil && IsPermanent(err) {
		return withRecipient(err, to)
	}
	return err
}

func (c *smtpConn) data(raw []byte) (string, error) {
	if err := c.cmdExpect(354, "DATA"); err != nil {
		return "", err
	}
	w := c.tp.DotWriter()
	if _, err := w.Write(raw); err != nil {
		_ = w.Close()
		return "", Transient(fmt.Errorf("smtp write message: %w", err))
	}
	if err := w.Close(); err != nil {
		return "", Transient(fmt.Errorf("smtp finish message: %w", err))
	}
	code, msg, err := readBoundedSMTPResponse(c.tp.R, 250)
	if err != nil {
		if code == 0 {
			return "", Transient(fmt.Errorf("smtp read acceptance: %w", err))
		}
		return "", classifySMTP(code, msg)
	}
	return acceptanceID(msg), nil
}

func acceptanceID(msg string) string {
	msg = strings.Join(strings.Fields(msg), " ")
	if len(msg) >= len("ok ") && asciiFoldEqual(msg[:len("ok ")], "ok ") {
		return strings.TrimSpace(msg[len("ok "):])
	}
	if at := lastIndexASCIIFold(msg, "queued as "); at >= 0 {
		return strings.TrimSpace(msg[at+len("queued as "):])
	}
	return msg
}

func asciiFoldEqual(s, lowerASCII string) bool {
	if len(s) != len(lowerASCII) {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lowerASCII[i] {
			return false
		}
	}
	return true
}

func lastIndexASCIIFold(s, lowerASCII string) int {
	for i := len(s) - len(lowerASCII); i >= 0; i-- {
		if asciiFoldEqual(s[i:i+len(lowerASCII)], lowerASCII) {
			return i
		}
	}
	return -1
}
