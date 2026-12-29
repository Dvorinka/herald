// Package imap is the IMAP inbound source transport: a small client
// for one existing mailbox. It speaks just enough IMAP4rev1 over TLS
// to do the job — greeting, LOGIN or AUTHENTICATE XOAUTH2, CAPABILITY,
// SELECT INBOX, UID SEARCH UNSEEN, UID FETCH (BODY.PEEK[]), UID STORE
// +FLAGS (\Seen), IDLE/DONE, LOGOUT — with no third-party dependency.
// Folders beyond INBOX and move/delete acknowledgement are follow-ups.
//
// Acknowledge semantics: a message is flagged \Seen only after herald
// has committed its raw bytes (inbound.AcceptPushed, duplicate
// detection included). The FETCH uses BODY.PEEK[] so reading never
// marks mail read early, and a failed STORE leaves FETCH failures
// unflagged so the next poll retries. Mail is left in place.
package imap

import (
	"bufio"
	"bytes"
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

	"github.com/Dvorinka/herald/internal/netguard"
)

const (
	defaultTimeout      = 30 * time.Second
	defaultMaxLiterales = 40 << 20 // matches the default inbound size limit
	maxLineBytes        = 1 << 20
	maxResponseLines    = 100000
	maxResponseBytes    = 32 << 20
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
	// Folder is the mailbox selected after sign-in; empty selects
	// INBOX.
	Folder string
	// AccessToken, when set, signs in with AUTHENTICATE XOAUTH2
	// (SASL) instead of LOGIN and Password is ignored. The caller
	// exchanges the stored refresh token for it (see ExchangeRefreshToken).
	AccessToken string

	TLSConfig              *tls.Config // nil: system roots, ServerName=Host, TLS 1.2+
	AllowLoopbackPlaintext bool
	MaxMessageBytes        int64 // 0: 40 MiB
	Timeout                time.Duration
	// Guard, when set, validates the resolved IP before dialing (and
	// pins TLS to Host). Nil (production default via Dial) uses a
	// default guard for non-plaintext dials. DisableGuard is the
	// test seam for in-process loopback servers.
	Guard        *netguard.Guard
	DisableGuard bool
}

// Session is one signed-in mailbox connection. The poller depends on
// this interface so poll logic can be tested against a fake; the real
// implementation is Client.
type Session interface {
	UnseenUIDs(ctx context.Context) ([]uint32, error)
	Fetch(ctx context.Context, uid uint32) ([]byte, error)
	MarkSeen(ctx context.Context, uid uint32) error
	Move(ctx context.Context, uid uint32, folder string) error
	Delete(ctx context.Context, uid uint32) error
	UIDValidity() uint32
	// SupportsIDLE reports whether the server advertised IDLE.
	SupportsIDLE() bool
	// Idle enters IDLE for at most maxWait (the poll interval backstop)
	// and reports whether the server signalled a change (EXISTS and
	// friends) before the wait expired. It always leaves IDLE with
	// DONE and the selected mailbox still chosen.
	Idle(ctx context.Context, maxWait time.Duration) (woke bool, err error)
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
	caps        map[string]bool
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
	if cfg.Host == "" || cfg.Username == "" || (cfg.Password == "" && cfg.AccessToken == "") {
		return nil, errors.New("imap: host, username and a password or OAuth2 access token are required")
	}
	if _, err := quoteIMAP(cfg.Username); err != nil {
		return nil, err
	}
	if cfg.AccessToken == "" {
		if _, err := quoteIMAP(cfg.Password); err != nil {
			return nil, err
		}
	} else if _, err := XOAUTH2Payload(cfg.Username, cfg.AccessToken); err != nil {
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
	} else if !cfg.DisableGuard {
		guard := cfg.Guard
		if guard == nil {
			guard = netguard.NewDefault()
		}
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
		// Bound the whole guarded dial (TCP + TLS handshake) by the
		// configured timeout: a peer that accepts TCP but stalls the
		// handshake must fail at the deadline, not hang forever on a
		// context.Background() caller.
		dialCtx, cancel := context.WithDeadline(ctx, deadline)
		defer cancel()
		conn, err = guard.DialTLSContext(dialCtx, "tcp", addr, tlsCfg)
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
	c.noteCapabilities(line)
	if c.cfg.AccessToken != "" {
		if err := c.authenticateXOAUTH2(ctx); err != nil {
			return fmt.Errorf("imap login: %w", err)
		}
	} else {
		user, _ := quoteIMAP(c.cfg.Username)
		pass, _ := quoteIMAP(c.cfg.Password)
		if _, err := c.do(ctx, "LOGIN "+user+" "+pass); err != nil {
			return fmt.Errorf("imap login: %w", err)
		}
	}
	c.fetchCapabilities(ctx)
	folder := c.cfg.Folder
	if folder == "" {
		folder = "INBOX"
	}
	// Plain-token folder names go unquoted (the common INBOX case
	// stays byte-identical to the historical SELECT INBOX); anything
	// needing quoting uses a quoted string.
	selectArg := folder
	if strings.ContainsAny(folder, " 	\r\n\x00\"\\") || folder == "" {
		q, err := quoteIMAP(folder)
		if err != nil {
			return fmt.Errorf("imap select folder: %w", err)
		}
		selectArg = q
	}
	lines, err := c.doCollect(ctx, "SELECT "+selectArg)
	if err != nil {
		return fmt.Errorf("imap select folder: %w", err)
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

// authenticateXOAUTH2 sends AUTHENTICATE XOAUTH2 with the SASL initial
// response. On failure some servers first send a bare "+" continuation
// carrying base64 error detail; the SASL exchange is closed with an
// empty line, as the mechanism requires, before the tagged NO arrives.
func (c *Client) authenticateXOAUTH2(ctx context.Context) error {
	payload, err := XOAUTH2Payload(c.cfg.Username, c.cfg.AccessToken)
	if err != nil {
		return err
	}
	tag := c.nextTag()
	if err := c.writeLine(ctx, tag+" AUTHENTICATE XOAUTH2 "+payload); err != nil {
		return err
	}
	for {
		line, err := c.readLine()
		if err != nil {
			return fmt.Errorf("imap authenticate: %w", err)
		}
		if status, ok := taggedStatus(line, tag); ok {
			if status == "OK" {
				return nil
			}
			return fmt.Errorf("imap authenticate refused: %s", truncateLine(remainder(line, tag)))
		}
		if line == "+" || strings.HasPrefix(line, "+ ") {
			if err := c.writeLine(ctx, ""); err != nil {
				return err
			}
		}
	}
}

// noteCapabilities records capability names from any line that carries
// a CAPABILITY response or a [CAPABILITIES ...] greeting code.
func (c *Client) noteCapabilities(line string) {
	if c.caps == nil {
		c.caps = map[string]bool{}
	}
	var names string
	if i := strings.Index(strings.ToUpper(line), "[CAPABILITIES "); i >= 0 {
		rest := line[i+len("[CAPABILITIES "):]
		names, _, _ = strings.Cut(rest, "]")
	} else if strings.HasPrefix(line, "* CAPABILITY ") {
		names = strings.TrimPrefix(line, "* CAPABILITY ")
	} else {
		return
	}
	for _, f := range strings.Fields(names) {
		c.caps[strings.ToUpper(f)] = true
	}
}

// fetchCapabilities asks once, best-effort: a server that refuses
// CAPABILITY (broken, but LOGIN already worked) simply advertises
// nothing, and IDLE stays off for this connection.
func (c *Client) fetchCapabilities(ctx context.Context) {
	lines, err := c.doCollect(ctx, "CAPABILITY")
	if err != nil {
		return
	}
	for _, l := range lines {
		c.noteCapabilities(l)
	}
}

func (c *Client) SupportsIDLE() bool { return c.caps["IDLE"] }

// Idle waits for server changes. Implementation: send IDLE, then read
// until an untagged change notification (EXISTS/RECENT/EXPUNGE/FETCH/
// VANISHED), the maxWait deadline, or ctx cancellation. Every exit
// sends DONE and drains the tagged completion, so the connection is
// back in the selected state and reusable for the next command.
func (c *Client) Idle(ctx context.Context, maxWait time.Duration) (bool, error) {
	if !c.SupportsIDLE() {
		return false, errors.New("imap: server does not advertise IDLE")
	}
	if maxWait <= 0 {
		maxWait = c.deadline
	}
	// Bound the read by maxWait (or the caller's ctx deadline, whichever
	// is sooner) and interrupt it on ctx cancellation: net.Conn has no
	// context, so cancellation moves the deadline to now.
	deadline := time.Now().Add(maxWait)
	if cd, ok := ctx.Deadline(); ok && cd.Before(deadline) {
		deadline = cd
	}
	if err := c.conn.SetDeadline(deadline); err != nil {
		return false, err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.conn.SetDeadline(time.Now()) })
	defer stop()

	tag := c.nextTag()
	// Written directly, not via writeLine: writeLine would reset the
	// connection deadline this wait just bounded.
	if _, err := io.WriteString(c.conn, tag+" IDLE\r\n"); err != nil {
		return false, err
	}
	woke := false
	var readErr error
loop:
	for {
		line, err := c.readLine()
		if err != nil {
			readErr = err
			break
		}
		switch {
		case idleNotifyRE.MatchString(line):
			woke = true
			break loop
		case strings.HasPrefix(line, "* BYE"):
			readErr = fmt.Errorf("imap idle: server closed the connection: %s", truncateLine(line))
			break loop
		case strings.HasPrefix(line, "+"):
			// The "+ idling" continuation; keep waiting.
		default:
			// Other untagged lines (OK notices etc.) do not wake us.
		}
	}
	// Leave IDLE whatever happened above (except a dead connection,
	// where DONE cannot land and the caller abandons the session).
	if readErr == nil || isTimeoutErr(readErr) || ctx.Err() != nil {
		_ = c.conn.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.WriteString(c.conn, "DONE\r\n")
		for {
			line, err := c.readLine()
			if err != nil {
				break
			}
			if status, ok := taggedStatus(line, tag); ok {
				if status != "OK" && readErr == nil {
					readErr = fmt.Errorf("imap idle refused: %s", truncateLine(remainder(line, tag)))
				}
				break
			}
		}
	}
	if ctx.Err() != nil {
		return woke, ctx.Err()
	}
	if readErr != nil && !isTimeoutErr(readErr) {
		return woke, readErr
	}
	return woke, nil
}

func isTimeoutErr(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

var (
	uidValidityRE = regexp.MustCompile(`\[UIDVALIDITY (\d+)\]`)
	uidRE         = regexp.MustCompile(`\bUID (\d+)`)
	literalRE     = regexp.MustCompile(`\{(\d+)\}$`)
	searchRE      = regexp.MustCompile(`^\* SEARCH(?:\s+(.*))?$`)
	idleNotifyRE  = regexp.MustCompile(`^\* \d+ (EXISTS|RECENT|EXPUNGE|FETCH)\b|^\* VANISHED\b`)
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
	// ReadSlice caps each allocation at the bufio buffer size; accumulate
	// only up to maxLineBytes so a hostile server cannot force an unbounded
	// allocation with one newline-free line.
	var b strings.Builder
	for {
		frag, err := c.r.ReadSlice('\n')
		if b.Len()+len(frag) > maxLineBytes {
			return "", errors.New("imap: server line too long")
		}
		b.Write(frag)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			// A literal may end at EOF without a newline on a broken server;
			// callers that expected a line treat any such partial as error.
			return "", err
		}
		return strings.TrimRight(b.String(), "\r\n"), nil
	}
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
	totalBytes := 0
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
		totalBytes += len(line)
		if len(lines) >= maxResponseLines || totalBytes > maxResponseBytes {
			return nil, fmt.Errorf("imap %s: server response too large", cmdVerb(cmd))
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
			if sawLiteral {
				return nil, errors.New("imap UID FETCH: server returned multiple message literals")
			}
			sawLiteral = true
			raw = nil
			maxBytes := c.cfg.maxMessageBytes()
			if n > maxBytes {
				tooLarge = true
				// Drain a slightly oversize literal to keep the stream in
				// sync; refuse absurd declared sizes outright so a hostile
				// server cannot pin the worker copying gigabytes.
				if n > maxBytes+maxBytes || n > 256<<20 {
					return nil, fmt.Errorf("imap UID FETCH: message over the %d-byte limit", maxBytes)
				}
				if _, err := io.CopyN(io.Discard, c.r, n); err != nil {
					return nil, fmt.Errorf("imap UID FETCH: discarding oversize literal: %w", err)
				}
			} else {
				var buf bytes.Buffer
				if n > 0 {
					grow := int(n)
					if grow > 64<<10 {
						grow = 64 << 10
					}
					buf.Grow(grow)
				}
				if _, err := io.CopyN(&buf, c.r, n); err != nil {
					return nil, fmt.Errorf("imap UID FETCH: reading literal: %w", err)
				}
				raw = buf.Bytes()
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

// Move files uid into folder via UID MOVE, falling back to
// COPY + STORE \Deleted + EXPUNGE when the server refuses MOVE
// (RFC 6851 is not universal). A fallback failure mid-sequence
// leaves a copy behind; the poller's dedupe makes the retry safe.
func (c *Client) Move(ctx context.Context, uid uint32, folder string) error {
	quoted, err := quoteIMAP(folder)
	if err != nil {
		return err
	}
	if _, err := c.do(ctx, fmt.Sprintf("UID MOVE %d %s", uid, quoted)); err == nil {
		return nil
	}
	if _, err := c.do(ctx, fmt.Sprintf("UID COPY %d %s", uid, quoted)); err != nil {
		return err
	}
	return c.Delete(ctx, uid)
}

// Delete flags uid \Deleted and expunges the mailbox.
func (c *Client) Delete(ctx context.Context, uid uint32) error {
	if _, err := c.do(ctx, fmt.Sprintf("UID STORE %d +FLAGS (\\Deleted)", uid)); err != nil {
		return err
	}
	_, err := c.do(ctx, "EXPUNGE")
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
