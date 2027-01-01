package provider

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/pqc"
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
	// DialContext dials MX hosts. Default uses Guard when set, else a
	// net.Dialer with a 10s timeout. Tests inject a mapping dialer.
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)
	// Guard enforces SSRF/egress policy on recipient MX hosts (including
	// when ProxyURL is configured). Nil leaves dialing unrestricted only
	// when DialContext is explicitly injected.
	Guard *netguard.Guard
	// LocalAddr binds outbound connections to a source address
	// ("203.0.113.5" or "203.0.113.5:0"). Empty leaves the OS choice.
	LocalAddr string
	// LocalAddrs is an IP pool: connections round-robin across the
	// listed source addresses (each accepted in the same forms as
	// LocalAddr). When non-empty it takes precedence over LocalAddr.
	// This is the binding half of IP-pool sending; automated
	// warm-up schedules are future work (see ROADMAP).
	LocalAddrs []string
	// ProxyURL routes outbound MX connections through a proxy:
	// socks5://[user:pass@]host:port (RFC 1928/1929) or
	// http(s)://[user:pass@]host:port (HTTP CONNECT tunnel). Empty
	// dials directly. Stdlib-only, so no new dependencies.
	ProxyURL string
	// MTASTSClient fetches MTA-STS policies. Nil uses a netguard-guarded
	// client (MTA-STS policy hosts are public by definition).
	MTASTSClient *http.Client
	// MTASTSBaseURL overrides the policy fetch base (tests): the fetch
	// URL becomes "<base>/.well-known/mta-sts.txt". Empty fetches
	// https://mta-sts.<domain>/.well-known/mta-sts.txt.
	MTASTSBaseURL string
	// MTASTSResolver supplies TXT lookups for _mta-sts.<domain>. Nil
	// uses Resolver when it implements LookupTXT (the default system
	// resolver does). A resolver without TXT support yields no
	// policy, so delivery stays opportunistic and backwards
	// compatible — and never surprises with real-DNS TXT lookups.
	MTASTSResolver TXTResolver

	rootCAs *x509.CertPool
}

// TXTResolver is the optional DNS capability MTA-STS discovery needs.
type TXTResolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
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

	mtastsMu       sync.Mutex
	mtastsCache    map[string]mtastsEntry
	mtastsInflight map[string]*mtastsCall
	localAddr      *net.TCPAddr
	localAddrs     []*net.TCPAddr
	poolCounter    atomic.Uint64
	proxyURL       *url.URL
}

type mtastsEntry struct {
	policy    *mtastsPolicy // nil policy = no policy published (cached negative)
	expiresAt time.Time
}

type mtastsCall struct {
	done   chan struct{}
	policy *mtastsPolicy
}

// mtastsPolicy is a parsed RFC 8461 policy file.
type mtastsPolicy struct {
	mode   string // enforce | testing | none
	mx     []string
	maxAge time.Duration
}

// maxMTACache bounds cached MTA-STS policies per adapter.
const maxMTACache = 256

// MTA-STS cache policy: definitive no-policy answers (NXDOMAIN/no TXT,
// 404, malformed policy) cache for an hour; transient failures (network,
// timeout, 429, 5xx) cache briefly so a resolver/policy-host hiccup
// cannot disable enforcement for an hour; context cancellation is never
// cached; positive policies cache up to their max_age (capped sane max)
// and max_age 0 is never cached.
const (
	mtastsNegativeTTL    = time.Hour
	mtastsTransientTTL   = 30 * time.Second
	mtastsMaxPositiveTTL = 7 * 24 * time.Hour
)

type mtastsFetchResult struct {
	policy *mtastsPolicy
	ttl    time.Duration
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
	d := &Direct{cfg: cfg, mtastsCache: map[string]mtastsEntry{}}
	for _, a := range cfg.LocalAddrs {
		ta, err := parseLocalAddr(a)
		if err != nil {
			return nil, err
		}
		d.localAddrs = append(d.localAddrs, ta)
	}
	if len(d.localAddrs) == 0 && cfg.LocalAddr != "" {
		ta, err := parseLocalAddr(cfg.LocalAddr)
		if err != nil {
			return nil, err
		}
		d.localAddr = ta
	}
	if cfg.ProxyURL != "" {
		u, err := url.Parse(cfg.ProxyURL)
		if err != nil || (u.Scheme != "socks5" && u.Scheme != "socks5h" && u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("direct proxy_url %q must be a socks5:// or http(s):// URL with a host", cfg.ProxyURL)
		}
		d.proxyURL = u
	}
	return d, nil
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

func parseLocalAddr(v string) (*net.TCPAddr, error) {
	a := v
	if _, _, err := net.SplitHostPort(a); err != nil {
		a = net.JoinHostPort(a, "0")
	}
	ta, err := net.ResolveTCPAddr("tcp", a)
	if err != nil {
		return nil, fmt.Errorf("direct local_addr %q: %w", v, err)
	}
	return ta, nil
}

func (d *Direct) sourceAddr(override string) (*net.TCPAddr, error) {
	if override != "" {
		return parseLocalAddr(override)
	}
	if len(d.localAddrs) > 0 {
		return d.localAddrs[(d.poolCounter.Add(1)-1)%uint64(len(d.localAddrs))], nil
	}
	return d.localAddr, nil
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
		c, err := d.connect(ctx, t, false, "")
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
	policy := d.mtastsPolicyFor(ctx, domain)
	enforce := policy != nil && policy.mode == "enforce"
	if enforce {
		var kept []mxTarget
		for _, t := range targets {
			if mxMatchesPolicy(t.host, policy) {
				kept = append(kept, t)
			}
		}
		if len(kept) == 0 {
			return "", Transient(fmt.Errorf("direct: MTA-STS enforce policy for %s allows only %v; no MX host matches", domain, policy.mx))
		}
		targets = kept
	}
	var lastErr error
	for _, t := range targets {
		id, err := d.attempt(ctx, t, msg, rcpts, enforce)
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

func (d *Direct) attempt(ctx context.Context, t mxTarget, msg Message, rcpts []string, enforceTLS bool) (string, error) {
	c, err := d.connect(ctx, t, enforceTLS, msg.LocalAddr)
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
func (d *Direct) connect(ctx context.Context, t mxTarget, enforceTLS bool, localOverride string) (*directConn, error) {
	addr := net.JoinHostPort(t.host, strconv.Itoa(d.cfg.Port))
	raw, err := d.dialMX(ctx, addr, localOverride)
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
	if enforceTLS && (code >= 500 || !hasExtension(ext, "STARTTLS")) {
		c.close()
		return nil, Transient(fmt.Errorf("direct: MTA-STS enforce requires STARTTLS but %s does not advertise it", t.host))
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
	code, msg, err := readBoundedSMTPResponse(c.tp.R, 220)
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
	for i := 0; i < maxSMTPReplyLines; i++ {
		line, err := readBoundedSMTPLine(c.tp.R, maxSMTPReplyLineBytes)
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
			return b.String(), code
		}
	}
	return b.String(), 0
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
	t := tls.Client(c.conn, pqc.ClientTLSConfig("", &tls.Config{ServerName: c.host, MinVersion: tls.VersionTLS12, RootCAs: c.cfg.rootCAs}))
	if err := t.Handshake(); err != nil {
		return Transient(fmt.Errorf("direct: starttls to %s: %w", c.host, err))
	}
	pqc.RecordHandshake(t.ConnectionState())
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
	code, msg, err := readBoundedSMTPResponse(c.tp.R, want)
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
	code, msg, err := readBoundedSMTPResponse(c.tp.R, 250)
	if err != nil {
		if code == 0 {
			return "", Transient(fmt.Errorf("direct: read acceptance: %w", err))
		}
		return "", classifySMTP(code, msg)
	}
	return acceptanceID(msg), nil
}

// dialMX dials one MX address honouring an injected dialer, Guard
// (including before proxying), a configured proxy, or the default
// dialer (with LocalAddr binding).
func (d *Direct) dialMX(ctx context.Context, addr string, localOverride ...string) (net.Conn, error) {
	if d.cfg.DialContext != nil {
		return d.cfg.DialContext(ctx, "tcp", addr)
	}
	override := ""
	if len(localOverride) > 0 {
		override = localOverride[0]
	}
	local, err := d.sourceAddr(override)
	if err != nil {
		return nil, err
	}
	if d.proxyURL != nil {
		if d.cfg.Guard != nil {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if err := d.cfg.Guard.ValidateHost(ctx, host); err != nil {
				return nil, err
			}
		}
		dialer := net.Dialer{Timeout: 10 * time.Second, LocalAddr: local}
		return dialViaProxy(ctx, dialer, d.proxyURL, addr)
	}
	if d.cfg.Guard != nil {
		var laddr net.Addr
		if local != nil {
			laddr = local
		}
		return d.cfg.Guard.DialContextWithLocalAddr(ctx, "tcp", addr, laddr)
	}
	dialer := net.Dialer{Timeout: 10 * time.Second, LocalAddr: local}
	return dialer.DialContext(ctx, "tcp", addr)
}

// dialViaProxy opens a tunnel to addr through a SOCKS5 (RFC 1928) or
// HTTP CONNECT proxy using only the stdlib, so go.mod stays untouched.
func dialViaProxy(ctx context.Context, dialer net.Dialer, proxy *url.URL, addr string) (net.Conn, error) {
	proxyAddr := proxy.Host
	if _, _, err := net.SplitHostPort(proxyAddr); err != nil {
		def := "1080"
		if proxy.Scheme == "http" || proxy.Scheme == "https" {
			def = "80"
			if proxy.Scheme == "https" {
				def = "443"
			}
		}
		proxyAddr = net.JoinHostPort(proxyAddr, def)
	}
	conn, err := dialer.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (net.Conn, error) { _ = conn.Close(); return nil, err }
	if proxy.Scheme == "https" {
		host, _, _ := net.SplitHostPort(proxyAddr)
		tconn := tls.Client(conn, pqc.ClientTLSConfig("", &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}))
		if err := tconn.HandshakeContext(ctx); err != nil {
			return fail(err)
		}
		pqc.RecordHandshake(tconn.ConnectionState())
		conn = tconn
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	defer func() { _ = conn.SetDeadline(time.Time{}) }()
	if proxy.Scheme == "http" || proxy.Scheme == "https" {
		var b strings.Builder
		fmt.Fprintf(&b, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n", addr, addr)
		if proxy.User != nil {
			pw, _ := proxy.User.Password()
			cred := base64.StdEncoding.EncodeToString([]byte(proxy.User.Username() + ":" + pw))
			fmt.Fprintf(&b, "Proxy-Authorization: Basic %s\r\n", cred)
		}
		b.WriteString("\r\n")
		if _, err := io.WriteString(conn, b.String()); err != nil {
			return fail(err)
		}
		br := bufio.NewReader(conn)
		resp, err := http.ReadResponse(br, &http.Request{Method: "CONNECT"})
		if err != nil {
			return fail(fmt.Errorf("proxy CONNECT: %w", err))
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return fail(fmt.Errorf("proxy CONNECT %s: HTTP %d", addr, resp.StatusCode))
		}
		if br.Buffered() > 0 {
			return &bufferedConn{Conn: conn, r: br}, nil
		}
		return conn, nil
	}
	// SOCKS5 (RFC 1928): greeting, optional RFC 1929 auth, CONNECT.
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return fail(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return fail(err)
	}
	methods := []byte{0x05, 0x01, 0x00}
	if proxy.User != nil {
		methods = []byte{0x05, 0x02, 0x00, 0x02}
	}
	if _, err := conn.Write(methods); err != nil {
		return fail(err)
	}
	var sel [2]byte
	if _, err := io.ReadFull(conn, sel[:]); err != nil {
		return fail(err)
	}
	if sel[0] != 0x05 {
		return fail(fmt.Errorf("proxy %s: bad SOCKS version %d", proxy.Host, sel[0]))
	}
	if sel[1] == 0x02 {
		if proxy.User == nil {
			return fail(fmt.Errorf("proxy %s requires auth", proxy.Host))
		}
		pw, _ := proxy.User.Password()
		uname, passwd := proxy.User.Username(), pw
		if len(uname) > 255 || len(passwd) > 255 {
			return fail(fmt.Errorf("proxy %s: credentials too long", proxy.Host))
		}
		msg := []byte{0x01, byte(len(uname))}
		msg = append(msg, uname...)
		msg = append(msg, byte(len(passwd)))
		msg = append(msg, passwd...)
		if _, err := conn.Write(msg); err != nil {
			return fail(err)
		}
		var st [2]byte
		if _, err := io.ReadFull(conn, st[:]); err != nil {
			return fail(err)
		}
		if st[1] != 0x00 {
			return fail(fmt.Errorf("proxy %s: auth rejected", proxy.Host))
		}
	} else if sel[1] != 0x00 {
		return fail(fmt.Errorf("proxy %s: no acceptable auth method %d", proxy.Host, sel[1]))
	}
	req := []byte{0x05, 0x01, 0x00}
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			req = append(req, 0x01)
			req = append(req, v4...)
		} else {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return fail(fmt.Errorf("proxy %s: hostname too long", proxy.Host))
		}
		req = append(req, 0x03, byte(len(host)))
		req = append(req, host...)
	}
	req = append(req, byte(port>>8), byte(port))
	if _, err := conn.Write(req); err != nil {
		return fail(err)
	}
	head := make([]byte, 4)
	if _, err := io.ReadFull(conn, head); err != nil {
		return fail(err)
	}
	if head[1] != 0x00 {
		return fail(fmt.Errorf("proxy CONNECT %s: SOCKS reply %d", addr, head[1]))
	}
	skip := 0
	switch head[3] {
	case 0x01:
		skip = 4
	case 0x04:
		skip = 16
	case 0x03:
		var lb [1]byte
		if _, err := io.ReadFull(conn, lb[:]); err != nil {
			return fail(err)
		}
		skip = int(lb[0])
	default:
		return fail(fmt.Errorf("proxy %s: bad reply address type %d", proxy.Host, head[3]))
	}
	if _, err := io.CopyN(io.Discard, conn, int64(skip+2)); err != nil {
		return fail(err)
	}
	return conn, nil
}

// bufferedConn drains unread bytes from a bufio.Reader (for example, an
// upstream server-speaks-first SMTP greeting coalesced with an HTTP CONNECT
// 200 response) before reading directly from the underlying net.Conn.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) {
	return b.r.Read(p)
}

// --- MTA-STS (RFC 8461) ---

type noTXTResolver struct{}

func (noTXTResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	return nil, &net.DNSError{Err: "no TXT resolver configured", Name: name, IsNotFound: true}
}

func (d *Direct) txtResolver() TXTResolver {
	if d.cfg.MTASTSResolver != nil {
		return d.cfg.MTASTSResolver
	}
	if r, ok := d.cfg.Resolver.(TXTResolver); ok {
		return r
	}
	// An injected MX resolver without TXT support opts out of
	// MTA-STS discovery (no surprise real-DNS lookups in tests or
	// embedded use); set MTASTSResolver to enable it.
	return noTXTResolver{}
}

func dnsNotFound(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) && dnsErr.IsNotFound
}

// mtastsPolicyFor resolves a domain's policy through the bounded cache
// with a single-flight fetch per domain (concurrent callers share one
// discovery/fetch). Cache entries store definitive negatives and short
// transient negatives separately; canceled contexts are never cached.
func (d *Direct) mtastsPolicyFor(ctx context.Context, domain string) *mtastsPolicy {
	domain = strings.ToLower(strings.TrimSpace(domain))
	now := time.Now()
	d.mtastsMu.Lock()
	if d.mtastsCache != nil {
		if e, ok := d.mtastsCache[domain]; ok && now.Before(e.expiresAt) {
			p := e.policy
			d.mtastsMu.Unlock()
			return p
		}
	}
	if call, ok := d.mtastsInflight[domain]; ok {
		d.mtastsMu.Unlock()
		select {
		case <-call.done:
			return call.policy
		case <-ctx.Done():
			return nil
		}
	}
	if d.mtastsInflight == nil {
		d.mtastsInflight = map[string]*mtastsCall{}
	}
	call := &mtastsCall{done: make(chan struct{})}
	d.mtastsInflight[domain] = call
	d.mtastsMu.Unlock()

	res := d.fetchMTASSPolicyResult(ctx, domain)
	now = time.Now()
	d.mtastsMu.Lock()
	if res.ttl > 0 {
		d.cacheMTASSPolicyLocked(domain, res.policy, now.Add(res.ttl))
	} else if d.mtastsCache != nil {
		// max_age 0 (or canceled): never cache; drop any stale entry so
		// the next send re-fetches instead of honoring an older TTL.
		delete(d.mtastsCache, domain)
	}
	delete(d.mtastsInflight, domain)
	call.policy = res.policy
	close(call.done)
	d.mtastsMu.Unlock()
	return res.policy
}

func (d *Direct) cacheMTASSPolicyLocked(domain string, policy *mtastsPolicy, expiresAt time.Time) {
	if d.mtastsCache == nil {
		d.mtastsCache = map[string]mtastsEntry{}
	}
	if _, exists := d.mtastsCache[domain]; !exists && len(d.mtastsCache) >= maxMTACache {
		now := time.Now()
		for k, e := range d.mtastsCache {
			if now.After(e.expiresAt) {
				delete(d.mtastsCache, k)
			}
		}
		if len(d.mtastsCache) >= maxMTACache {
			// Still full: evict the entry expiring soonest (deterministic tie by domain).
			var victim string
			var victimExp time.Time
			for k, e := range d.mtastsCache {
				if victim == "" || e.expiresAt.Before(victimExp) || (e.expiresAt.Equal(victimExp) && k < victim) {
					victim, victimExp = k, e.expiresAt
				}
			}
			if victim != "" {
				delete(d.mtastsCache, victim)
			}
		}
	}
	d.mtastsCache[domain] = mtastsEntry{policy: policy, expiresAt: expiresAt}
}

func (d *Direct) cacheMTASSPolicy(domain string, policy *mtastsPolicy, expiresAt time.Time) {
	d.mtastsMu.Lock()
	defer d.mtastsMu.Unlock()
	d.cacheMTASSPolicyLocked(domain, policy, expiresAt)
}

// fetchMTASSPolicy discovers and fetches the policy for domain, returning
// only the parsed policy (compatibility wrapper around the result).
func (d *Direct) fetchMTASSPolicy(ctx context.Context, domain string) *mtastsPolicy {
	return d.fetchMTASSPolicyResult(ctx, domain).policy
}

// fetchMTASSPolicyResult discovers and fetches the policy for domain and
// returns the policy plus how long its answer may be cached. Any
// discovery/fetch failure yields a nil policy (no policy): MTA-STS governs
// only domains that publish one, and a transient policy outage must not
// hard-fail otherwise-opportunistic delivery.
func (d *Direct) fetchMTASSPolicyResult(ctx context.Context, domain string) mtastsFetchResult {
	txts, err := d.txtResolver().LookupTXT(ctx, "_mta-sts."+domain)
	if err != nil {
		if ctx.Err() != nil {
			return mtastsFetchResult{ttl: 0}
		}
		if dnsNotFound(err) {
			return mtastsFetchResult{ttl: mtastsNegativeTTL}
		}
		return mtastsFetchResult{ttl: mtastsTransientTTL}
	}
	var id string
	for _, txt := range txts {
		kv := parseSemicolonKV(txt)
		if kv["v"] == "STSv1" && kv["id"] != "" {
			id = kv["id"]
			break
		}
	}
	if id == "" {
		return mtastsFetchResult{ttl: mtastsNegativeTTL}
	}
	fetchURL := "https://mta-sts." + domain + "/.well-known/mta-sts.txt"
	if d.cfg.MTASTSBaseURL != "" {
		fetchURL = strings.TrimRight(d.cfg.MTASTSBaseURL, "/") + "/.well-known/mta-sts.txt"
	}
	baseClient := d.cfg.MTASTSClient
	if baseClient == nil {
		baseClient = netguard.NewDefault().HTTPClient(10 * time.Second)
	}
	cloned := *baseClient
	cloned.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client := &cloned
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, fetchURL, nil)
	if err != nil {
		return mtastsFetchResult{ttl: mtastsNegativeTTL}
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return mtastsFetchResult{ttl: 0}
		}
		return mtastsFetchResult{ttl: mtastsTransientTTL}
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusNotFound:
		return mtastsFetchResult{ttl: mtastsNegativeTTL}
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return mtastsFetchResult{ttl: mtastsTransientTTL}
	default:
		// Redirects are not followed; other non-200 answers are not a policy.
		return mtastsFetchResult{ttl: mtastsNegativeTTL}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		if ctx.Err() != nil {
			return mtastsFetchResult{ttl: 0}
		}
		return mtastsFetchResult{ttl: mtastsTransientTTL}
	}
	policy := parseMTASSPolicy(string(body))
	if policy == nil {
		return mtastsFetchResult{ttl: mtastsNegativeTTL}
	}
	if policy.maxAge == 0 {
		return mtastsFetchResult{policy: policy, ttl: 0}
	}
	ttl := policy.maxAge
	if ttl > mtastsMaxPositiveTTL {
		ttl = mtastsMaxPositiveTTL
	}
	return mtastsFetchResult{policy: policy, ttl: ttl}
}

func parseSemicolonKV(s string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(s, ";") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		out[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
	}
	return out
}

func parseMTASSPolicy(body string) *mtastsPolicy {
	p := &mtastsPolicy{}
	seenVersion := false
	seenMaxAge := false
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		switch k {
		case "version":
			if v != "STSv1" {
				return nil
			}
			seenVersion = true
		case "mode":
			p.mode = strings.ToLower(v)
		case "mx":
			if v != "" {
				p.mx = append(p.mx, strings.ToLower(strings.TrimSuffix(v, ".")))
			}
		case "max_age":
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return nil
			}
			seenMaxAge = true
			p.maxAge = time.Duration(n) * time.Second
		}
	}
	if !seenVersion || (p.mode != "enforce" && p.mode != "testing" && p.mode != "none") || !seenMaxAge {
		return nil
	}
	// mode: none may legitimately publish no mx patterns; enforce and
	// testing must name at least one (RFC 8461 §3.2).
	if p.mode != "none" && len(p.mx) == 0 {
		return nil
	}
	return p
}

// mxMatchesPolicy reports whether host matches any policy mx pattern.
// A "*.example.com" pattern matches a host with exactly one label
// left of example.com (RFC 8461 §3.3); a bare pattern must match exactly.
func mxMatchesPolicy(host string, p *mtastsPolicy) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, pat := range p.mx {
		if strings.HasPrefix(pat, "*.") {
			suffix := pat[1:] // ".example.com"
			if strings.HasSuffix(host, suffix) {
				prefix := strings.TrimSuffix(host, suffix)
				if len(prefix) > 0 && !strings.Contains(prefix, ".") {
					return true
				}
			}
			continue
		}
		if host == pat {
			return true
		}
	}
	return false
}

var _ Tester = (*Direct)(nil)
