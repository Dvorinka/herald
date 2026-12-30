package smtp

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Dvorinka/herald/internal/mailproto/sasl"
)

// DialOptions configures Dial.
type DialOptions struct {
	Hostname    string
	Timeout     time.Duration
	TLSConfig   *tls.Config
	ImplicitTLS bool
	RequireTLS  bool
	Dialer      *net.Dialer
	LocalAddr   net.Addr
}

// Client is a clean-room SMTP client.
type Client struct {
	conn       net.Conn
	br         *bufio.Reader
	bw         *bufio.Writer
	ctx        context.Context
	timeout    time.Duration
	hostname   string
	serverHost string
	tlsActive  bool
	extensions map[string]string

	closeOnce sync.Once
	stopWatch chan struct{}
	watcher   sync.WaitGroup
}

// Dial connects to addr, reads the greeting, negotiates EHLO/STARTTLS as
// configured and returns a ready client.
func Dial(ctx context.Context, addr string, opts *DialOptions) (*Client, error) {
	if opts == nil {
		opts = &DialOptions{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	dialer := opts.Dialer
	if dialer == nil {
		dialer = &net.Dialer{Timeout: opts.Timeout}
	}
	if opts.LocalAddr != nil {
		dialer.LocalAddr = opts.LocalAddr
	}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	tlsActive := false
	if opts.ImplicitTLS {
		if opts.TLSConfig == nil {
			_ = conn.Close()
			return nil, errors.New("smtp: implicit TLS requires a TLS config")
		}
		tlsConn, err := wrapTLS(ctx, conn, opts.TLSConfig, host, opts.Timeout)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		conn = tlsConn
		tlsActive = true
	}
	c, err := newClient(ctx, conn, opts, tlsActive)
	if err != nil {
		_ = conn.Close()
		if c != nil {
			_ = c.Close()
		}
		return nil, err
	}
	c.serverHost = host
	if err := c.Hello(c.hostname); err != nil {
		_ = c.Close()
		return nil, err
	}
	if !c.tlsActive && opts.TLSConfig != nil {
		if c.HasExtension("STARTTLS") {
			if err := c.StartTLS(opts.TLSConfig); err != nil {
				_ = c.Close()
				return nil, err
			}
			if err := c.Hello(c.hostname); err != nil {
				_ = c.Close()
				return nil, err
			}
		} else if opts.RequireTLS {
			_ = c.Close()
			return nil, errors.New("smtp: server does not support STARTTLS")
		}
	}
	return c, nil
}

func wrapTLS(ctx context.Context, conn net.Conn, cfg *tls.Config, serverHost string, timeout time.Duration) (*tls.Conn, error) {
	clone := cfg.Clone()
	if clone.ServerName == "" {
		clone.ServerName = serverHost
	}
	tconn := tls.Client(conn, clone)
	if ctx != nil {
		if deadline, ok := ctx.Deadline(); ok {
			_ = tconn.SetDeadline(deadline)
		}
	}
	if timeout > 0 {
		_ = tconn.SetDeadline(time.Now().Add(timeout))
	}
	if err := tconn.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	_ = tconn.SetDeadline(time.Time{})
	return tconn, nil
}

func newClient(ctx context.Context, conn net.Conn, opts *DialOptions, tlsActive bool) (*Client, error) {
	hostname := opts.Hostname
	if hostname == "" {
		hostname = "localhost"
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	c := &Client{
		conn:       conn,
		br:         bufio.NewReaderSize(conn, 4096),
		bw:         bufio.NewWriterSize(conn, 4096),
		ctx:        ctx,
		timeout:    timeout,
		hostname:   hostname,
		tlsActive:  tlsActive,
		extensions: map[string]string{},
		stopWatch:  make(chan struct{}),
	}
	c.watcher.Add(1)
	go func() {
		defer c.watcher.Done()
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-c.stopWatch:
		}
	}()
	if _, err := c.expect(220); err != nil {
		return c, err
	}
	return c, nil
}

func (c *Client) setDeadline() {
	d := time.Now().Add(c.timeout)
	if c.ctx != nil {
		if deadline, ok := c.ctx.Deadline(); ok && deadline.Before(d) {
			d = deadline
		}
	}
	_ = c.conn.SetDeadline(d)
}

func (c *Client) mapError(err error) error {
	if err == nil {
		return nil
	}
	if c.ctx != nil && c.ctx.Err() != nil {
		return c.ctx.Err()
	}
	return err
}

func (c *Client) writeLine(line string) error {
	c.setDeadline()
	if _, err := c.bw.WriteString(line + "\r\n"); err != nil {
		return c.mapError(err)
	}
	if err := c.bw.Flush(); err != nil {
		return c.mapError(err)
	}
	return nil
}

const (
	maxClientReplyLineBytes = 16 << 10
	maxClientReplyLines     = 64
)

func (c *Client) readReply() (int, string, error) {
	var parts []string
	for i := 0; i < maxClientReplyLines; i++ {
		c.setDeadline()
		var buf []byte
		for {
			frag, err := c.br.ReadSlice('\n')
			if len(buf)+len(frag) > maxClientReplyLineBytes {
				return 0, "", fmt.Errorf("smtp: reply line exceeds %d bytes", maxClientReplyLineBytes)
			}
			buf = append(buf, frag...)
			if err == bufio.ErrBufferFull {
				continue
			}
			if err != nil {
				return 0, "", c.mapError(err)
			}
			break
		}
		line := trimLineEnding(string(buf))
		if len(line) < 3 {
			return 0, "", fmt.Errorf("smtp: malformed reply %q", line)
		}
		code, err := strconv.Atoi(line[:3])
		if err != nil {
			return 0, "", fmt.Errorf("smtp: malformed reply %q", line)
		}
		sep := byte(' ')
		text := ""
		if len(line) >= 4 {
			sep = line[3]
			text = line[4:]
		}
		parts = append(parts, text)
		if sep != '-' {
			return code, strings.Join(parts, "\n"), nil
		}
	}
	return 0, "", fmt.Errorf("smtp: reply exceeds %d lines", maxClientReplyLines)
}

func parseEnhanced(text string) (EnhancedCode, string) {
	first, rest, _ := strings.Cut(text, "\n")
	fields := strings.Fields(first)
	if len(fields) > 0 {
		parts := strings.Split(fields[0], ".")
		if len(parts) == 3 {
			a, e1 := strconv.Atoi(parts[0])
			b, e2 := strconv.Atoi(parts[1])
			c, e3 := strconv.Atoi(parts[2])
			if e1 == nil && e2 == nil && e3 == nil {
				trimmed := strings.TrimSpace(strings.TrimPrefix(first, fields[0]))
				if rest != "" {
					trimmed += "\n" + rest
				}
				return EnhancedCode{a, b, c}, trimmed
			}
		}
	}
	return EnhancedCode{}, text
}

func (c *Client) replyError(code int, text string) error {
	ec, msg := parseEnhanced(text)
	if msg == "" {
		msg = text
	}
	return &SMTPError{Code: code, EnhancedCode: ec, Message: msg}
}

func (c *Client) expect(allowed ...int) (string, error) {
	code, text, err := c.readReply()
	if err != nil {
		return "", err
	}
	for _, want := range allowed {
		if code == want {
			return text, nil
		}
	}
	return "", c.replyError(code, text)
}

// Hello sends EHLO and falls back to HELO when the server rejects EHLO.
func (c *Client) Hello(name string) error {
	if name == "" {
		name = "localhost"
	}
	if err := validateLine(name); err != nil {
		return err
	}
	c.hostname = name
	c.extensions = map[string]string{}
	if err := c.writeLine("EHLO " + name); err != nil {
		return err
	}
	code, text, err := c.readReply()
	if err != nil {
		return err
	}
	if code == 250 {
		for _, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			key := strings.ToUpper(fields[0])
			if key == "AUTH" && len(fields) > 1 {
				c.extensions[key] = strings.ToUpper(strings.Join(fields[1:], " "))
			} else if len(fields) > 1 {
				c.extensions[key] = strings.Join(fields[1:], " ")
			} else {
				c.extensions[key] = ""
			}
		}
		return nil
	}
	if code >= 500 && code < 600 {
		if err := c.writeLine("HELO " + name); err != nil {
			return err
		}
		if _, err := c.expect(250); err != nil {
			return err
		}
		return nil
	}
	return c.replyError(code, text)
}

// StartTLS upgrades the connection to TLS. Call Hello again after StartTLS to
// refresh advertised extensions (Dial does this automatically).
func (c *Client) StartTLS(cfg *tls.Config) error {
	if c.tlsActive {
		return errors.New("smtp: TLS is already active")
	}
	if cfg == nil {
		return errors.New("smtp: TLS config is required")
	}
	if err := c.writeLine("STARTTLS"); err != nil {
		return err
	}
	if _, err := c.expect(220); err != nil {
		return err
	}
	serverHost := c.serverHost
	if serverHost == "" {
		serverHost = c.hostname
	}
	tconn, err := wrapTLS(c.ctx, c.conn, cfg, serverHost, c.timeout)
	if err != nil {
		return c.mapError(err)
	}
	c.conn = tconn
	c.br = bufio.NewReaderSize(tconn, 4096)
	c.bw = bufio.NewWriterSize(tconn, 4096)
	c.tlsActive = true
	c.extensions = map[string]string{}
	return nil
}

// Extensions returns advertised EHLO extensions keyed by uppercase name.
func (c *Client) Extensions() map[string]string {
	out := make(map[string]string, len(c.extensions))
	for k, v := range c.extensions {
		out[k] = v
	}
	return out
}

// HasExtension reports whether the server advertised the named extension.
func (c *Client) HasExtension(name string) bool {
	_, ok := c.extensions[strings.ToUpper(name)]
	return ok
}

func (c *Client) authMechanisms() []string {
	val := c.extensions["AUTH"]
	if val == "" {
		return nil
	}
	return strings.Fields(strings.ToUpper(val))
}

// Auth selects PLAIN or LOGIN from the server's advertised mechanisms.
func (c *Client) Auth(username, password string) error {
	mechs := c.authMechanisms()
	switch {
	case containsString(mechs, "PLAIN"):
		return c.AuthMechanism("PLAIN", username, password)
	case containsString(mechs, "LOGIN"):
		return c.AuthMechanism("LOGIN", username, password)
	default:
		return errors.New("smtp: server does not advertise AUTH PLAIN or LOGIN")
	}
}

func containsString(list []string, want string) bool {
	for _, v := range list {
		if strings.EqualFold(v, want) {
			return true
		}
	}
	return false
}

// AuthMechanism authenticates with the named SASL mechanism (PLAIN, LOGIN or
// CRAM-MD5).
func (c *Client) AuthMechanism(mech, username, password string) error {
	mech = strings.ToUpper(strings.TrimSpace(mech))
	if mechs := c.authMechanisms(); len(mechs) > 0 && !containsString(mechs, mech) {
		return fmt.Errorf("smtp: server does not advertise AUTH %s", mech)
	}
	var sc sasl.Client
	switch mech {
	case "PLAIN":
		sc = sasl.NewPlainClient("", username, password)
	case "LOGIN":
		sc = sasl.NewLoginClient(username, password)
	case "CRAM-MD5":
		sc = sasl.NewCramMD5Client(username, password)
	default:
		return fmt.Errorf("smtp: unsupported AUTH mechanism %q", mech)
	}
	_, ir, err := sc.Start()
	if err != nil {
		return err
	}
	cmd := "AUTH " + mech
	if len(ir) > 0 {
		cmd += " " + base64.StdEncoding.EncodeToString(ir)
	}
	if err := c.writeLine(cmd); err != nil {
		return err
	}
	for {
		code, text, err := c.readReply()
		if err != nil {
			return err
		}
		switch code {
		case 235:
			return nil
		case 334:
			challenge, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
			if err != nil {
				return fmt.Errorf("smtp: decode auth challenge: %w", err)
			}
			resp, err := sc.Next(challenge)
			if err != nil {
				return err
			}
			if err := c.writeLine(base64.StdEncoding.EncodeToString(resp)); err != nil {
				return err
			}
		default:
			return c.replyError(code, text)
		}
	}
}

func validateLine(s string) error {
	if strings.ContainsAny(s, "\r\n") {
		return errors.New("smtp: command argument contains newline")
	}
	return nil
}

// Mail starts a mail transaction.
func (c *Client) Mail(from string) error {
	if err := validateLine(from); err != nil {
		return err
	}
	if err := c.writeLine("MAIL FROM:<" + from + ">"); err != nil {
		return err
	}
	_, err := c.expect(250)
	return err
}

// Rcpt adds one recipient.
func (c *Client) Rcpt(to string) error {
	if err := validateLine(to); err != nil {
		return err
	}
	if err := c.writeLine("RCPT TO:<" + to + ">"); err != nil {
		return err
	}
	_, err := c.expect(250, 251)
	return err
}

// Data starts message data transfer and returns a dot-stuffing writer. Closing
// the writer sends the terminating dot and reads the server's final reply.
func (c *Client) Data() (io.WriteCloser, error) {
	if err := c.writeLine("DATA"); err != nil {
		return nil, err
	}
	if _, err := c.expect(354); err != nil {
		return nil, err
	}
	return &dataWriter{c: c, atLineStart: true}, nil
}

type dataWriter struct {
	c           *Client
	atLineStart bool
	err         error
	closed      bool
}

func (w *dataWriter) Write(p []byte) (int, error) {
	if w.closed {
		return 0, errors.New("smtp: write to closed data writer")
	}
	if w.err != nil {
		return 0, w.err
	}
	w.c.setDeadline()
	for _, b := range p {
		if w.atLineStart && b == '.' {
			if err := w.c.bw.WriteByte('.'); err != nil {
				w.err = w.c.mapError(err)
				return 0, w.err
			}
		}
		if err := w.c.bw.WriteByte(b); err != nil {
			w.err = w.c.mapError(err)
			return 0, w.err
		}
		if b == '\n' {
			w.atLineStart = true
		} else {
			w.atLineStart = false
		}
	}
	return len(p), nil
}

func (w *dataWriter) Close() error {
	if w.closed {
		return w.err
	}
	w.closed = true
	if w.err != nil {
		return w.err
	}
	w.c.setDeadline()
	if !w.atLineStart {
		if _, err := w.c.bw.WriteString("\r\n"); err != nil {
			w.err = w.c.mapError(err)
			return w.err
		}
	}
	if _, err := w.c.bw.WriteString(".\r\n"); err != nil {
		w.err = w.c.mapError(err)
		return w.err
	}
	if err := w.c.bw.Flush(); err != nil {
		w.err = w.c.mapError(err)
		return w.err
	}
	if _, err := w.c.expect(250); err != nil {
		w.err = err
		return err
	}
	return nil
}

// Reset aborts the current transaction.
func (c *Client) Reset() error {
	if err := c.writeLine("RSET"); err != nil {
		return err
	}
	_, err := c.expect(250)
	return err
}

// Noop sends NOOP.
func (c *Client) Noop() error {
	if err := c.writeLine("NOOP"); err != nil {
		return err
	}
	_, err := c.expect(250)
	return err
}

// Quit sends QUIT and closes the connection.
func (c *Client) Quit() error {
	err := c.writeLine("QUIT")
	if err == nil {
		_, err = c.expect(221)
	}
	closeErr := c.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// Close closes the connection and stops the context watcher.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		close(c.stopWatch)
		c.watcher.Wait()
	})
	return c.conn.Close()
}

// Code extracts an SMTP status code from a protocol error.
func Code(err error) int {
	var se *SMTPError
	if errors.As(err, &se) {
		return se.Code
	}
	return 0
}

// IsPermanent reports a 5xx permanent SMTP failure.
func IsPermanent(err error) bool {
	code := Code(err)
	return code >= 500 && code < 600
}

// IsTransient reports a 4xx transient SMTP failure or a timeout.
func IsTransient(err error) bool {
	code := Code(err)
	if code >= 400 && code < 500 {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}
