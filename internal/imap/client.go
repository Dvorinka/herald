// Package imap is the IMAP inbound source transport: a small polling
// client for one existing mailbox. It speaks just enough IMAP4rev1 over
// TLS to do the job — greeting, LOGIN, SELECT INBOX, UID SEARCH UNSEEN,
// UID FETCH (BODY.PEEK[]), UID STORE +FLAGS (\Seen), LOGOUT — with no
// third-party dependency. IDLE, folders beyond INBOX, move/delete
// acknowledgement and OAuth2 (XOAUTH2) signing are follow-ups; this
// slice is polling with a mailbox/app password only.
//
// Acknowledge semantics: a message is flagged \Seen only after herald
// has committed its raw bytes (inbound.AcceptPushed, duplicate
// detection included). The FETCH uses BODY.PEEK[] so reading never
// marks mail read early, and a failed STORE leaves FETCH failures
// unflagged so the next poll retries. Mail is left in place.
package imap

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	defaultTimeout      = 30 * time.Second
	defaultMaxLiterales = 40 << 20 // matches the default inbound size limit
	maxLineBytes        = 1 << 20
)

// Config is one mailbox sign-in. TLS is always used with system roots
// unless AllowLoopbackPlaintext is set and Host is loopback — a
// development/test escape hatch that can never send a password to a
// non-loopback host in cleartext.
type Config struct {
	Host     string
	Port     int // 993 when zero
	Username string
	Password string

	TLSConfig              *tls.Config // nil: system roots, ServerName=Host, TLS 1.2+
	AllowLoopbackPlaintext bool
	MaxMessageBytes        int64 // 0: 40 MiB
	Timeout                time.Duration
}

// Session is one signed-in mailbox connection. The poller depends on
// this interface so poll logic can be tested against a fake; the real
// implementation is Client.
type Session interface {
	UnseenUIDs(ctx context.Context) ([]uint32, error)
	Fetch(ctx context.Context, uid uint32) ([]byte, error)
	MarkSeen(ctx context.Context, uid uint32) error
	UIDValidity() uint32
	Close() error
}

// IsLoopbackHost reports whether host names this machine: a loopback
// IP literal or "localhost".
func IsLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (c Config) port() int {
	if c.Port != 0 {
		return c.Port
	}
	return 993
}

func (c Config) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return defaultTimeout
}

func (c Config) maxMessageBytes() int64 {
	if c.MaxMessageBytes > 0 {
		return c.MaxMessageBytes
	}
	return defaultMaxLiterales
}

func (c Config) usePlaintext() bool {
	return c.AllowLoopbackPlaintext && IsLoopbackHost(c.Host)
}

// Client is a live IMAP Session. Not safe for concurrent use.
type Client struct {
	conn        net.Conn
	r           *bufio.Reader
	cfg         Config
	tagSeq      int
	deadline    time.Duration
	uidValidity uint32
	closed      bool
}

var _ Session = (*Client)(nil)

func quoteIMAP(s string) (string, error) {
	if strings.ContainsAny(s, "\r\n\x00") {
		return "", errors.New("imap: credential contains a line break")
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		if r == '"' || r == '\\' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('"')
	return b.String(), nil
}

// Dial connects, reads the server greeting, signs in with LOGIN and
// selects INBOX. On any failure the connection is closed.
func Dial(ctx context.Context, cfg Config) (*Client, error) {
	if cfg.Host == "" || cfg.Username == "" || cfg.Password == "" {
		return nil, errors.New("imap: host, username and password are required")
	}
	if _, err := quoteIMAP(cfg.Username); err != nil {
		return nil, err
	}
	if _, err := quoteIMAP(cfg.Password); err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.port()))
	deadline := time.Now().Add(cfg.timeout())
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	d := net.Dialer{Deadline: deadline}
	var conn net.Conn
	var err error
	if cfg.usePlaintext() {
		conn, err = d.DialContext(ctx, "tcp", addr)
	} else {
		tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: cfg.Host}
		if cfg.TLSConfig != nil {
			tlsCfg = cfg.TLSConfig.Clone()
			if tlsCfg.ServerName == "" {
				tlsCfg.ServerName = cfg.Host
			}
			if tlsCfg.MinVersion == 0 {
				tlsCfg.MinVersion = tls.VersionTLS12
			}
		}
		conn, err = (&tls.Dialer{NetDialer: &d, Config: tlsCfg}).DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return nil, fmt.Errorf("imap dial %s: %w", cfg.Host, err)
	}
	c := &Client{conn: conn, r: bufio.NewReader(conn), cfg: cfg, deadline: cfg.timeout()}
	if err := c.handshake(ctx); err != nil {
		conn.Close()
		return nil, err
	}
	return c, nil
}

func (c *Client) handshake(ctx context.Context) error {
	if err := c.setDeadline(ctx); err != nil {
		return err
	}
	line, err := c.readLine()
	if err != nil {
		return fmt.Errorf("imap greeting: %w", err)
	}
	if !strings.HasPrefix(line, "* OK") {
		return fmt.Errorf("imap greeting refused: %s", truncateLine(line))
	}
	user, _ := quoteIMAP(c.cfg.Username)
	pass, _ := quoteIMAP(c.cfg.Password)
	if _, err := c.do(ctx, "LOGIN "+user+" "+pass); err != nil {
		return fmt.Errorf("imap login: %w", err)
	}
	lines, err := c.doCollect(ctx, "SELECT INBOX")
	if err != nil {
		return fmt.Errorf("imap select inbox: %w", err)
	}
	for _, l := range lines {
		if m := uidValidityRE.FindStringSubmatch(l); m != nil {
			if n, err := strconv.ParseUint(m[1], 10, 32); err == nil {
				c.uidValidity = uint32(n)
			}
		}
	}
	return nil
}

var (
	uidValidityRE = regexp.MustCompile(`\[UIDVALIDITY (\d+)\]`)
	uidRE         = regexp.MustCompile(`\bUID (\d+)`)
	literalRE     = regexp.MustCompile(`\{(\d+)\}$`)
	searchRE      = regexp.MustCompile(`^\* SEARCH(?:\s+(.*))?$`)
)

func truncateLine(s string) string {
	if len(s) > 120 {
		return s[:120]
	}
	return s
}

func (c *Client) setDeadline(ctx context.Context) error {
	d := time.Now().Add(c.deadline)
	if cd, ok := ctx.Deadline(); ok && cd.Before(d) {
		d = cd
	}
	return c.conn.SetDeadline(d)
}

func (c *Client) nextTag() string {
	c.tagSeq++
	return "a" + strconv.Itoa(c.tagSeq)
}

func (c *Client) readLine() (string, error) {
	line, err := c.r.ReadString('\n')
	if err != nil {
		// A literal may end at EOF without a newline on a broken server;
		// callers that expected a line treat any such partial as error.
		return "", err
	}
	if len(line) > maxLineBytes {
		return "", errors.New("imap: server line too long")
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func (c *Client) writeLine(ctx context.Context, line string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.setDeadline(ctx); err != nil {
		return err
	}
	_, err := io.WriteString(c.conn, line+"\r\n")
	return err
}

// do sends one tagged command and drains replies until the tagged
// completion, returning the untagged/other lines. A NO/BAD completion
// is an error carrying the server text (never credentials).
func (c *Client) doCollect(ctx context.Context, cmd string) ([]string, error) {
	tag := c.nextTag()
	if err := c.writeLine(ctx, tag+" "+cmd); err != nil {
		return nil, err
	}
	var lines []string
	for {
		line, err := c.readLine()
		if err != nil {
			return nil, fmt.Errorf("imap %s: %w", cmdVerb(cmd), err)
		}
		if status, ok := taggedStatus(line, tag); ok {
			if status == "OK" {
				return lines, nil
			}
			return nil, fmt.Errorf("imap %s refused: %s", cmdVerb(cmd), truncateLine(remainder(line, tag)))
		}
		lines = append(lines, line)
	}
}

func (c *Client) do(ctx context.Context, cmd string) ([]string, error) {
	return c.doCollect(ctx, cmd)
}

func cmdVerb(cmd string) string {
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return "command"
	}
	// UID FETCH/STORE/SEARCH: keep the verb pair, drop arguments.
	if fields[0] == "UID" && len(fields) > 1 {
		return "UID " + fields[1]
	}
	return fields[0]
}

func taggedStatus(line, tag string) (string, bool) {
	rest, ok := strings.CutPrefix(line, tag+" ")
	if !ok {
		return "", false
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "", true
	}
	return fields[0], true
}

func remainder(line, tag string) string {
	rest := strings.TrimPrefix(line, tag+" ")
	if i := strings.IndexByte(rest, ' '); i >= 0 {
		return rest[i+1:]
	}
	return rest
}

func (c *Client) UIDValidity() uint32 { return c.uidValidity }

// UnseenUIDs returns the UIDs of unseen INBOX messages, ascending.
func (c *Client) UnseenUIDs(ctx context.Context) ([]uint32, error) {
	lines, err := c.doCollect(ctx, "UID SEARCH UNSEEN")
	if err != nil {
		return nil, err
	}
	var out []uint32
	for _, l := range lines {
		m := searchRE.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		for _, tok := range strings.Fields(m[1]) {
			n, err := strconv.ParseUint(tok, 10, 32)
			if err != nil {
				return nil, fmt.Errorf("imap search: bad UID %q", tok)
			}
			out = append(out, uint32(n))
		}
	}
	return out, nil
}

// Fetch returns one message's raw bytes via BODY.PEEK[] so the read
// itself never flags it. The literal is consumed (and discarded when
// oversize) before the tagged completion is read, keeping the stream
// in sync; oversize comes back as an error and the message stays
// unseen for the operator to handle out of band.
func (c *Client) Fetch(ctx context.Context, uid uint32) ([]byte, error) {
	tag := c.nextTag()
	cmd := fmt.Sprintf("UID FETCH %d (UID BODY.PEEK[])", uid)
	if err := c.writeLine(ctx, tag+" "+cmd); err != nil {
		return nil, err
	}
	var raw []byte
	var sawLiteral bool
	tooLarge := false
	for {
		line, err := c.readLine()
		if err != nil {
			return nil, fmt.Errorf("imap UID FETCH: %w", err)
		}
		if m := literalRE.FindStringSubmatch(strings.TrimSpace(line)); m != nil && strings.Contains(line, "FETCH") {
			n, err := strconv.ParseInt(m[1], 10, 64)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("imap UID FETCH: bad literal size %q", m[1])
			}
			sawLiteral = true
			raw = nil
			if n > c.cfg.maxMessageBytes() {
				tooLarge = true
				if _, err := io.CopyN(io.Discard, c.r, n); err != nil {
					return nil, fmt.Errorf("imap UID FETCH: discarding oversize literal: %w", err)
				}
			} else {
				buf := make([]byte, n)
				if _, err := io.ReadFull(c.r, buf); err != nil {
					return nil, fmt.Errorf("imap UID FETCH: reading literal: %w", err)
				}
				raw = buf
			}
			// The server terminates the FETCH item with ")" on its own
			// line; the loop reads it as an ordinary line.
			continue
		}
		if status, ok := taggedStatus(line, tag); ok {
			if status != "OK" {
				return nil, fmt.Errorf("imap UID FETCH refused: %s", truncateLine(remainder(line, tag)))
			}
			break
		}
	}
	if !sawLiteral {
		return nil, errors.New("imap UID FETCH: server returned no message body")
	}
	if tooLarge {
		return nil, fmt.Errorf("imap UID FETCH: message over the %d-byte limit", c.cfg.maxMessageBytes())
	}
	return raw, nil
}

// MarkSeen sets \Seen on one message: the acknowledgement that the
// raw bytes are committed in herald.
func (c *Client) MarkSeen(ctx context.Context, uid uint32) error {
	_, err := c.doCollect(ctx, fmt.Sprintf("UID STORE %d +FLAGS (\\Seen)", uid))
	return err
}

// Close sends LOGOUT best-effort and closes the connection.
func (c *Client) Close() error {
	if c.closed {
		return nil
	}
	c.closed = true
	tag := c.nextTag()
	_ = c.conn.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = io.WriteString(c.conn, tag+" LOGOUT\r\n")
	// Drain briefly for the tagged OK; ignore every failure.
	for i := 0; i < 4; i++ {
		line, err := c.readLine()
		if err != nil {
			break
		}
		if _, ok := taggedStatus(line, tag); ok {
			break
		}
	}
	return c.conn.Close()
}
