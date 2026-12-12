package provider

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"net"
	"net/textproto"
	"strings"
	"time"
)

type SMTPConfig struct {
	Host     string
	Port     int
	Username string
	Password string
	Security string // starttls | tls | none
	HELO     string

	rootCAs *x509.CertPool
}

type SMTP struct {
	name string
	cfg  SMTPConfig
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
	return &SMTP{name: name, cfg: cfg}, nil
}

func (s *SMTP) Name() string { return s.name }

func (s *SMTP) Send(ctx context.Context, msg Message) (string, error) {
	c, err := s.connect(ctx)
	if err != nil {
		return "", err
	}
	defer c.close()
	if err := c.mail(msg.From); err != nil {
		return "", err
	}
	for _, rcpt := range append(append(append([]string{}, msg.To...), msg.CC...), msg.BCC...) {
		if err := c.rcpt(rcpt); err != nil {
			return "", err
		}
	}
	return c.data(msg.Raw)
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
}

func (s *SMTP) connect(ctx context.Context) (*smtpConn, error) {
	addr := net.JoinHostPort(s.cfg.Host, fmt.Sprint(s.cfg.Port))
	d := net.Dialer{Timeout: 10 * time.Second}
	raw, err := d.DialContext(ctx, "tcp", addr)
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
	if err := c.cmdExpect(250, "EHLO "+s.cfg.HELO); err != nil {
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
		if err := c.cmdExpect(250, "EHLO "+s.cfg.HELO); err != nil {
			c.close()
			return nil, err
		}
	}
	if s.cfg.Username != "" {
		auth := base64.StdEncoding.EncodeToString([]byte("\x00" + s.cfg.Username + "\x00" + s.cfg.Password))
		if err := c.cmdExpect(235, "AUTH PLAIN "+auth); err != nil {
			c.close()
			return nil, err
		}
	}
	return c, nil
}

func (c *smtpConn) wrapTLS() error {
	t := tls.Client(c.conn, &tls.Config{ServerName: c.cfg.Host, MinVersion: tls.VersionTLS12, RootCAs: c.cfg.rootCAs})
	if err := t.Handshake(); err != nil {
		return Transient(fmt.Errorf("smtp tls: %w", err))
	}
	c.conn = t
	c.tp = textproto.NewConn(t)
	_ = c.conn.SetDeadline(time.Now().Add(30 * time.Second))
	return nil
}

func (c *smtpConn) close() {
	_ = c.tp.PrintfLine("QUIT")
	_ = c.conn.Close()
}

func (c *smtpConn) expect(want int) error {
	code, msg, err := c.tp.ReadResponse(want)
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
	code, msg, err := c.tp.ReadResponse(250)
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
