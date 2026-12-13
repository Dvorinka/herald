package provider

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"sort"
	"strconv"
	"strings"
	"time"
)

// MXResolver is the subset of net.Resolver direct delivery needs. Tests
// inject a fake so no external DNS is touched.
type MXResolver interface {
	LookupMX(ctx context.Context, name string) ([]*net.MX, error)
	LookupHost(ctx context.Context, host string) ([]string, error)
}

// DirectConfig configures the direct-delivery adapter: herald itself is
// the MTA, delivering over port 25 to each recipient domain's MX hosts.
type DirectConfig struct {
	// HELO is the EHLO/HELO name presented to recipient servers. It
	// should forward-resolve to this host's public IP. Default localhost.
	HELO string
	// Port is the destination SMTP port. Default 25.
	Port int
	// ProbeDomain is the well-known domain TestConnection probes.
	// Default gmail.com.
	ProbeDomain string
	// Resolver resolves MX/A records. Default net.DefaultResolver.
	Resolver MXResolver
	// DialContext dials MX hosts. Default is a net.Dialer with a 10s
	// timeout. Tests inject a mapping dialer.
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)

	rootCAs *x509.CertPool
}

// Direct delivers mail itself: per recipient domain it resolves MX
// records, then speaks SMTP to the MX hosts in preference order on port
// 25. STARTTLS is used when the server advertises it, with the
// certificate verified against the MX hostname. The message handed in
// (msg.Raw) is the outbox's shared MIME builder output, already
// DKIM-signed by the sending domain's herald key, and msg.From is the
// outbox's VERP return path for single-recipient sends — the same
// contract every other provider receives, so nothing here re-derives
// envelope or signing.
//
// Queueing: the Postgres outbox is the per-destination queue substitute
// for this MVP. The worker claims one email at a time; this adapter
// groups that email's recipients by domain and shares one SMTP session
// per domain. Per-destination claim ordering and the in-flight cap live
// in the store's claim query (store.DirectPerDestinationConcurrency,
// docs/transports.md); a dedicated per-destination queue table remains
// a follow-up if volume ever needs one.
type Direct struct {
	cfg DirectConfig
}

// NewDirect builds the adapter. A direct provider needs no credentials:
// any host that can reach port 25 with matching reverse DNS may use it.
func NewDirect(cfg DirectConfig) (*Direct, error) {
	if cfg.Port == 0 {
		cfg.Port = 25
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return nil, fmt.Errorf("direct port %d is not a TCP port", cfg.Port)
	}
	if cfg.HELO == "" {
		cfg.HELO = "localhost"
	}
	if cfg.ProbeDomain == "" {
		cfg.ProbeDomain = "gmail.com"
	}
	if cfg.Resolver == nil {
		cfg.Resolver = net.DefaultResolver
	}
	return &Direct{cfg: cfg}, nil
}

func (d *Direct) Name() string { return "direct" }

// Send delivers one claimed email. Recipients are grouped by domain
// (first-seen order); each group gets its own MX session. As with the
// smtp adapter, the first failure aborts the send: a permanent
// recipient rejection names that recipient so the outbox can
// auto-suppress it. Groups already delivered in this call stay
// delivered if a later group fails and the outbox retries — the same
// at-least-once caveat as any multi-recipient handoff.
func (d *Direct) Send(ctx context.Context, msg Message) (string, error) {
	rcpts := append(append(append([]string{}, msg.To...), msg.CC...), msg.BCC...)
	if len(rcpts) == 0 {
		return "", Permanent(fmt.Errorf("direct: no recipients"))
	}
	if len(msg.Raw) == 0 {
		return "", Permanent(fmt.Errorf("direct: no message body"))
	}
	var domains []string
	groups := map[string][]string{}
	for _, rcpt := range rcpts {
		at := strings.LastIndex(rcpt, "@")
		if at < 1 || at == len(rcpt)-1 {
			return "", withRecipient(Permanent(fmt.Errorf("direct: recipient %q has no domain", rcpt)), rcpt)
		}
		domain := strings.ToLower(strings.TrimSpace(rcpt[at+1:]))
		if _, seen := groups[domain]; !seen {
			domains = append(domains, domain)
		}
		groups[domain] = append(groups[domain], rcpt)
	}
	var ids []string
	for _, domain := range domains {
		id, err := d.deliver(ctx, msg, domain, groups[domain])
		if err != nil {
			return "", err
		}
		ids = append(ids, id)
	}
	return strings.Join(ids, ","), nil
}

// TestConnection probes one MX host of ProbeDomain: dial, greeting,
// EHLO (and STARTTLS when advertised), then QUIT. No mail is sent.
func (d *Direct) TestConnection(ctx context.Context) error {
	targets, err := d.targets(ctx, d.cfg.ProbeDomain)
	if err != nil {
		return err
	}
	var lastErr error
	for _, t := range targets {
		c, err := d.connect(ctx, t)
		if err != nil {
			lastErr = err
			continue
		}
		c.close()
		return nil
	}
	if lastErr != nil {
		return lastErr
	}
	return Transient(fmt.Errorf("direct: no MX host reachable for probe domain %s", d.cfg.ProbeDomain))
}

type mxTarget struct {
	host       string // dial host (MX hostname, or an A/AAAA address)
	serverName string // TLS server name (MX hostname, or the recipient domain)
}

func isNotFound(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) && dnsErr.IsNotFound
}

// targets resolves where to deliver for a recipient domain: MX hosts in
// ascending preference order, falling back to the domain's A/AAAA
// addresses when it publishes no MX (RFC 5321 §5.1 implicit MX). No MX
// and no address is a permanent failure naming the domain; a resolver
// outage is transient.
func (d *Direct) targets(ctx context.Context, domain string) ([]mxTarget, error) {
	mxs, err := d.cfg.Resolver.LookupMX(ctx, domain)
	if err != nil && !isNotFound(err) {
		return nil, Transient(fmt.Errorf("direct: MX lookup for %s: %w", domain, err))
	}
	if len(mxs) > 0 {
		// A null MX ("0 .") says the domain accepts no mail at all.
		if len(mxs) == 1 && strings.TrimSuffix(mxs[0].Host, ".") == "" {
			return nil, Permanent(fmt.Errorf("direct: %s publishes a null MX record and accepts no mail", domain))
		}
		sorted := append([]*net.MX{}, mxs...)
		sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Pref < sorted[j].Pref })
		seen := map[string]bool{}
		var out []mxTarget
		for _, mx := range sorted {
			host := strings.TrimSuffix(mx.Host, ".")
			if host == "" || seen[host] {
				continue
			}
			seen[host] = true
			out = append(out, mxTarget{host: host, serverName: host})
		}
		if len(out) > 0 {
			return out, nil
		}
		if err == nil {
			return nil, Permanent(fmt.Errorf("direct: %s publishes a null MX record and accepts no mail", domain))
		}
	}
	addrs, herr := d.cfg.Resolver.LookupHost(ctx, domain)
	if herr != nil && !isNotFound(herr) {
		return nil, Transient(fmt.Errorf("direct: address lookup for %s: %w", domain, herr))
	}
	if len(addrs) > 0 {
		out := make([]mxTarget, 0, len(addrs))
		for _, addr := range addrs {
			out = append(out, mxTarget{host: addr, serverName: domain})
		}
		return out, nil
	}
	return nil, Permanent(fmt.Errorf("direct: no MX or A/AAAA record for %s; the domain cannot receive mail", domain))
}

// greetingRefused marks a 5xx SMTP greeting. Unlike the smtp adapter
// (one relay, where a 5xx greeting is permanent), direct has several
// MX hosts to try: a refused greeting at one host moves to the next,
// and only when every host refuses does the failure classify — as
// transient, because a single domain's greeting policy is not proof
// the message is at fault.
type greetingRefused struct{ err error }

func (e *greetingRefused) Error() string { return e.err.Error() }
func (e *greetingRefused) Unwrap() error { return e.err }

// deliver tries a domain's hosts in order until one accepts the DATA.
// Transient failures and refused greetings move to the next host;
// permanent failures abort, mirroring smtp.go: a permanent envelope
// rejection is the message's or recipient's fault, not the host's.
func (d *Direct) deliver(ctx context.Context, msg Message, domain string, rcpts []string) (string, error) {
	targets, err := d.targets(ctx, domain)
	if err != nil {
		return "", err
	}
	var lastErr error
	for _, t := range targets {
		id, err := d.attempt(ctx, t, msg, rcpts)
		if err == nil {
			return id, nil
		}
		var refused *greetingRefused
		if errors.As(err, &refused) {
			lastErr = fmt.Errorf("direct: every MX host for %s refused the greeting (%s)", domain, refused.err)
			continue
		}
		if IsPermanent(err) {
			return "", err
		}
		lastErr = err
	}
	return "", Transient(fmt.Errorf("direct delivery to %s: %w", domain, lastErr))
}

func (d *Direct) attempt(ctx context.Context, t mxTarget, msg Message, rcpts []string) (string, error) {
	c, err := d.connect(ctx, t)
	if err != nil {
		return "", err
	}
	defer c.close()
	if err := c.mail(msg.From); err != nil {
		return "", err
	}
	for _, rcpt := range rcpts {
		if err := c.rcpt(rcpt); err != nil {
			return "", err
		}
	}
	return c.data(msg.Raw)
}

type directConn struct {
	conn net.Conn
	tp   *textproto.Conn
	cfg  DirectConfig
	host string // TLS server name for this session
}

// connect dials one MX host and runs greeting + EHLO (+STARTTLS when
// advertised, then a second EHLO), ready for MAIL FROM. Plaintext is
// used only when the server does not advertise STARTTLS; a failed TLS
// handshake after the server offered it is transient, never a silent
// plaintext fallback.
func (d *Direct) connect(ctx context.Context, t mxTarget) (*directConn, error) {
	addr := net.JoinHostPort(t.host, strconv.Itoa(d.cfg.Port))
	dial := d.cfg.DialContext
	if dial == nil {
		dialer := net.Dialer{Timeout: 10 * time.Second}
		dial = dialer.DialContext
	}
	raw, err := dial(ctx, "tcp", addr)
	if err != nil {
		return nil, Transient(fmt.Errorf("direct: connect %s: %w", addr, err))
	}
	c := &directConn{conn: raw, tp: textproto.NewConn(raw), cfg: d.cfg, host: t.serverName}
	_ = c.conn.SetDeadline(time.Now().Add(30 * time.Second))
	if err := c.greet(); err != nil {
		c.close()
		return nil, err
	}
	ext, code := c.ehlo()
	if code == 0 {
		c.close()
		return nil, Transient(fmt.Errorf("direct: EHLO to %s failed", t.host))
	}
	noTLS := false
	if code >= 500 {
		// Old servers answer 5xx to EHLO; HELO is the pre-ESMTP path.
		if err := c.cmdExpect(250, "HELO "+c.cfg.HELO); err != nil {
			c.close()
			return nil, err
		}
		noTLS = true
	} else if code != 250 {
		c.close()
		return nil, classifySMTP(code, ext)
	}
	if !noTLS && hasExtension(ext, "STARTTLS") {
		if err := c.cmdExpect(220, "STARTTLS"); err != nil {
			c.close()
			return nil, err
		}
		if err := c.wrapTLS(); err != nil {
			c.close()
			return nil, err
		}
		if _, code := c.ehlo(); code == 0 {
			c.close()
			return nil, Transient(fmt.Errorf("direct: EHLO after STARTTLS to %s failed", t.host))
		} else if code != 250 {
			c.close()
			return nil, classifySMTP(code, ext)
		}
	}
	return c, nil
}

func (c *directConn) greet() error {
	code, msg, err := c.tp.ReadResponse(220)
	if err != nil {
		if code == 0 {
			return Transient(fmt.Errorf("direct: read greeting: %w", err))
		}
		if code >= 500 {
			return &greetingRefused{err: fmt.Errorf("smtp %d %s", code, msg)}
		}
		return classifySMTP(code, msg)
	}
	return nil
}

// ehlo sends EHLO and reads the whole multiline reply itself so the
// advertised extensions (STARTTLS) are visible, which ReadResponse
// would swallow into one string the smtp adapter never needed to parse.
// It returns the extension text and the reply code; code 0 means the
// reply could not be read at all (a transient transport failure).
func (c *directConn) ehlo() (string, int) {
	if err := c.tp.PrintfLine("EHLO %s", c.cfg.HELO); err != nil {
		return "", 0
	}
	var b strings.Builder
	code := 0
	for {
		line, err := c.tp.ReadLine()
		if err != nil {
			return b.String(), 0
		}
		if len(line) < 3 {
			return b.String(), 0
		}
		n, cerr := strconv.Atoi(line[:3])
		if cerr != nil {
			return b.String(), 0
		}
		code = n
		if len(line) > 4 {
			b.WriteString(line[4:])
			b.WriteByte('\n')
		}
		if len(line) < 4 || line[3] != '-' {
			break
		}
	}
	return b.String(), code
}

func hasExtension(extensions, name string) bool {
	for _, line := range strings.Split(extensions, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && strings.EqualFold(fields[0], name) {
			return true
		}
	}
	return false
}

func (c *directConn) wrapTLS() error {
	t := tls.Client(c.conn, &tls.Config{ServerName: c.host, MinVersion: tls.VersionTLS12, RootCAs: c.cfg.rootCAs})
	if err := t.Handshake(); err != nil {
		return Transient(fmt.Errorf("direct: starttls to %s: %w", c.host, err))
	}
	c.conn = t
	c.tp = textproto.NewConn(t)
	_ = c.conn.SetDeadline(time.Now().Add(30 * time.Second))
	return nil
}

func (c *directConn) close() {
	_ = c.tp.PrintfLine("QUIT")
	_ = c.conn.Close()
}

func (c *directConn) expect(want int) error {
	code, msg, err := c.tp.ReadResponse(want)
	if err != nil {
		if code == 0 {
			return Transient(fmt.Errorf("direct: read: %w", err))
		}
		return classifySMTP(code, msg)
	}
	return nil
}

func (c *directConn) cmdExpect(want int, command string) error {
	if err := c.tp.PrintfLine("%s", command); err != nil {
		return Transient(fmt.Errorf("direct: write: %w", err))
	}
	return c.expect(want)
}

func (c *directConn) mail(from string) error {
	if from == "" {
		return Permanent(fmt.Errorf("empty envelope sender"))
	}
	return c.cmdExpect(250, fmt.Sprintf("MAIL FROM:<%s>", from))
}

func (c *directConn) rcpt(to string) error {
	err := c.cmdExpect(250, fmt.Sprintf("RCPT TO:<%s>", to))
	if err != nil && IsPermanent(err) {
		return withRecipient(err, to)
	}
	return err
}

func (c *directConn) data(raw []byte) (string, error) {
	if err := c.cmdExpect(354, "DATA"); err != nil {
		return "", err
	}
	w := c.tp.DotWriter()
	if _, err := w.Write(raw); err != nil {
		_ = w.Close()
		return "", Transient(fmt.Errorf("direct: write message: %w", err))
	}
	if err := w.Close(); err != nil {
		return "", Transient(fmt.Errorf("direct: finish message: %w", err))
	}
	code, msg, err := c.tp.ReadResponse(250)
	if err != nil {
		if code == 0 {
			return "", Transient(fmt.Errorf("direct: read acceptance: %w", err))
		}
		return "", classifySMTP(code, msg)
	}
	return acceptanceID(msg), nil
}

var _ Tester = (*Direct)(nil)
