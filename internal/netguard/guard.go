// Package netguard keeps outbound connections away from local network targets
// unless the operator explicitly allows one.
package netguard

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"github.com/Dvorinka/herald/internal/egress"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

var blockedTotal atomic.Int64

// BlockedCount returns the cumulative number of outbound destinations or
// redirects rejected by netguard in this process (for Prometheus metrics).
func BlockedCount() int64 {
	return blockedTotal.Load()
}

const lookupTimeout = 3 * time.Second

type lookupFunc func(context.Context, string) ([]netip.Addr, error)

type Guard struct {
	lookup   lookupFunc
	hosts    map[string]struct{}
	prefixes []netip.Prefix
}

func New(privateAllowlist string) (*Guard, error) {
	g := &Guard{lookup: lookupSystem, hosts: map[string]struct{}{}}
	for _, item := range strings.Split(privateAllowlist, ",") {
		item = strings.TrimSpace(strings.ToLower(item))
		if item == "" {
			continue
		}
		if prefix, err := netip.ParsePrefix(item); err == nil {
			g.prefixes = append(g.prefixes, prefix.Masked())
			continue
		}
		if addr, err := netip.ParseAddr(item); err == nil {
			addr = addr.Unmap()
			g.prefixes = append(g.prefixes, netip.PrefixFrom(addr, addr.BitLen()))
			continue
		}
		if strings.ContainsAny(item, "/\\@") {
			return nil, fmt.Errorf("webhook private allowlist item %q is not a hostname, IP or CIDR", item)
		}
		host := normalizeHost(item)
		if host == "" || len(host) > 253 {
			return nil, fmt.Errorf("webhook private allowlist item %q is not a valid hostname", item)
		}
		g.hosts[host] = struct{}{}
	}
	return g, nil
}

func NewDefault() *Guard {
	g, _ := New("")
	return g
}

func lookupSystem(ctx context.Context, host string) ([]netip.Addr, error) {
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	out := make([]netip.Addr, 0, len(ips))
	for _, ip := range ips {
		if addr, ok := netip.AddrFromSlice(ip); ok {
			out = append(out, addr.Unmap())
		}
	}
	return out, nil
}

func normalizeHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

func (g *Guard) allowed(host string, addr netip.Addr) bool {
	if _, ok := g.hosts[host]; ok {
		return true
	}
	for _, prefix := range g.prefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("192.88.99.0/24"),  // 6to4 relay anycast (RFC 7526)
	netip.MustParsePrefix("::/96"),           // deprecated IPv4-compatible IPv6
	netip.MustParsePrefix("::ffff:0:0:0/96"), // IPv4-translated (RFC 2765)
	netip.MustParsePrefix("64:ff9b:1::/48"),  // NAT64 local-use (RFC 8215)
	netip.MustParsePrefix("100::/64"),        // IPv6 discard (RFC 6666)
	netip.MustParsePrefix("fec0::/10"),       // deprecated site-local IPv6
	netip.MustParsePrefix("2001:2::/48"),     // benchmarking (RFC 5180)
	netip.MustParsePrefix("2001:db8::/32"),
}

func embeddedIPv4(addr netip.Addr) (netip.Addr, bool) {
	if addr.Is4() {
		return netip.Addr{}, false
	}
	b := addr.As16()
	asV4 := func(i int, xor bool) netip.Addr {
		v := [4]byte{b[i], b[i+1], b[i+2], b[i+3]}
		if xor {
			for j := range v {
				v[j] ^= 0xff
			}
		}
		return netip.AddrFrom4(v)
	}
	if b[0] == 0x00 && b[1] == 0x64 && b[2] == 0xff && b[3] == 0x9b && [8]byte(b[4:12]) == [8]byte{} {
		return asV4(12, false), true // NAT64 well-known prefix
	}
	if b[0] == 0x20 && b[1] == 0x02 {
		return asV4(2, false), true // 6to4
	}
	if b[0] == 0x20 && b[1] == 0x01 && b[2] == 0 && b[3] == 0 {
		return asV4(12, true), true // Teredo external address, inverted
	}
	return netip.Addr{}, false
}

func blocked(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() || addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return true
	}
	for _, prefix := range blockedPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	if v4, ok := embeddedIPv4(addr); ok && blocked(v4) {
		return true
	}
	return false
}

func (g *Guard) resolveAndValidate(ctx context.Context, host string) ([]netip.Addr, error) {
	host = normalizeHost(host)
	if host == "" {
		return nil, errors.New("webhook URL host is empty")
	}
	var ips []netip.Addr
	if addr, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{addr.Unmap()}
	} else {
		lookupCtx, cancel := context.WithTimeout(ctx, lookupTimeout)
		resolved, err := g.lookup(lookupCtx, host)
		cancel()
		if err != nil {
			return nil, fmt.Errorf("resolve webhook host %q: %w", host, err)
		}
		ips = resolved
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("webhook host %q has no IP addresses", host)
	}
	// Normalize IPv4-mapped IPv6 (::ffff:127.0.0.1) to IPv4 so every
	// later check (and the dial itself) sees the real address family.
	normalized := make([]netip.Addr, 0, len(ips))
	hasBlocked := false
	for _, addr := range ips {
		addr = addr.Unmap()
		normalized = append(normalized, addr)
		if blocked(addr) && !g.allowed(host, addr) {
			hasBlocked = true
		}
	}
	if hasBlocked {
		blockedTotal.Add(1)
		// Reject the whole destination when any answer is private/
		// local/non-public and not explicitly allowlisted: a mix of
		// public and private answers (DNS rebinding / round-robin)
		// must never get a chance to dial the private one.
		return nil, fmt.Errorf("webhook host %q resolves to a private, local or non-public address", host)
	}
	return normalized, nil
}

// ValidateHost resolves host and rejects any private, local or non-public
// address unless explicitly allowlisted.
func (g *Guard) ValidateHost(ctx context.Context, host string) error {
	_, err := g.resolveAndValidate(ctx, host)
	return err
}

func (g *Guard) ValidateURL(ctx context.Context, rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Hostname() == "" {
		return errors.New("webhook URL must be http or https with a host")
	}
	if u.User != nil {
		blockedTotal.Add(1)
		return errors.New("webhook URL must not contain credentials")
	}
	_, err = g.resolveAndValidate(ctx, u.Hostname())
	return err
}

const defaultMaxRedirects = 10

func (g *Guard) HTTPClient(timeout time.Duration) *http.Client {
	return g.HTTPClientWithMaxRedirects(timeout, defaultMaxRedirects)
}

// HTTPClientWithMaxRedirects is HTTPClient with an explicit redirect hop cap,
// keeping HTTPS-downgrade protection, userinfo blocking, cross-origin header
// stripping, and DNS/IP validation on every hop.
func (g *Guard) HTTPClientWithMaxRedirects(timeout time.Duration, maxRedirects int) *http.Client {
	if maxRedirects <= 0 {
		maxRedirects = defaultMaxRedirects
	}
	return &http.Client{
		Timeout:       timeout,
		CheckRedirect: g.checkRedirectMax(maxRedirects),
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           g.dialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          100,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ExpectContinueTimeout: time.Second,
		},
	}
}

// HTTPClientNoRedirects is HTTPClient that never follows a redirect:
// the 3xx response is returned to the caller as-is. Use for fetches
// (e.g. an SNS signing certificate) where a redirect could bounce the
// request to an attacker-chosen host.
func (g *Guard) HTTPClientNoRedirects(timeout time.Duration) *http.Client {
	c := g.HTTPClient(timeout)
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return c
}

var sensitiveRedirectHeaders = []string{
	"Authorization",
	"Proxy-Authorization",
	"Cookie",
	"X-Api-Key",
	"X-Auth-Token",
	"X-Gotify-Key",
	"X-Amz-Security-Token",
	"X-Herald-Operator-Token",
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	if !strings.EqualFold(a.Scheme, b.Scheme) || !strings.EqualFold(a.Hostname(), b.Hostname()) {
		return false
	}
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if strings.EqualFold(u.Scheme, "https") {
			return "443"
		}
		if strings.EqualFold(u.Scheme, "http") {
			return "80"
		}
		return ""
	}
	return port(a) == port(b)
}

func (g *Guard) checkRedirect(req *http.Request, via []*http.Request) error {
	return g.checkRedirectMax(defaultMaxRedirects)(req, via)
}

// checkRedirectMax validates every redirect hop: at most maxRedirects,
// http/https only, no URL userinfo credentials, no https->http downgrade,
// sensitive header stripping on cross-origin hops, and the target host must
// pass the same DNS/IP policy (the transport's DialContext revalidates again
// at connect time).
func (g *Guard) checkRedirectMax(maxRedirects int) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return errors.New("netguard: too many redirects")
		}
		if req.URL == nil {
			return errors.New("netguard: redirect has no URL")
		}
		if req.URL.User != nil {
			blockedTotal.Add(1)
			return errors.New("netguard: redirect URL must not contain credentials")
		}
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			blockedTotal.Add(1)
			return errors.New("netguard: redirect URL must be http or https")
		}
		if len(via) > 0 && via[0].URL != nil && via[0].URL.Scheme == "https" && req.URL.Scheme == "http" {
			blockedTotal.Add(1)
			return errors.New("netguard: redirect must not downgrade https to http")
		}
		if req.URL.Hostname() == "" {
			return errors.New("netguard: redirect URL host is empty")
		}
		if _, err := g.resolveAndValidate(req.Context(), req.URL.Hostname()); err != nil {
			return err
		}
		// Go's net/http copies initial headers from via[0] on every hop,
		// so strip sensitive headers whenever any hop leaves via[0]'s origin.
		crossOrigin := len(via) > 0 && !sameOrigin(via[0].URL, req.URL)
		for i := 1; !crossOrigin && i < len(via); i++ {
			if !sameOrigin(via[0].URL, via[i].URL) {
				crossOrigin = true
			}
		}
		if crossOrigin {
			for _, hdr := range sensitiveRedirectHeaders {
				req.Header.Del(hdr)
			}
		}
		return nil
	}
}

// DialContext is the exported guarded dialer for non-HTTP TCP
// transports (IMAP, SMTP): it resolves, rejects any destination with
// a non-public answer (unless explicitly allowlisted), and dials a
// validated IP directly.
func (g *Guard) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return g.dialContextWithLocal(ctx, network, addr, nil)
}

// DialContextWithLocalAddr is DialContext bound to localAddr when non-nil
// (used by direct delivery IP-pool binding while still enforcing netguard).
func (g *Guard) DialContextWithLocalAddr(ctx context.Context, network, addr string, localAddr net.Addr) (net.Conn, error) {
	return g.dialContextWithLocal(ctx, network, addr, localAddr)
}

// DialTLSContext dials addr through the guard and wraps the
// connection in TLS. The TLS ServerName defaults to the dialed host
// (certificate verification against the intended hostname is
// preserved); a caller-supplied config is cloned, never mutated.
func (g *Guard) DialTLSContext(ctx context.Context, network, addr string, tlsConfig *tls.Config) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host}
	if tlsConfig != nil {
		cfg = tlsConfig.Clone()
		if cfg.ServerName == "" {
			cfg.ServerName = host
		}
		if cfg.MinVersion == 0 {
			cfg.MinVersion = tls.VersionTLS12
		}
	}
	// Dial TCP through the guard first, then wrap in TLS pinned to
	// the intended hostname.
	raw, err := g.dialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	tlsConn := tls.Client(raw, cfg)
	// Bound the handshake by the caller's deadline even if ctx carries
	// no cancellation of its own: HandshakeContext honours ctx, and the
	// socket deadline is the backstop that interrupts a stalled peer.
	if deadline, ok := ctx.Deadline(); ok {
		_ = raw.SetDeadline(deadline)
	}
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		_ = raw.Close()
		return nil, err
	}
	_ = raw.SetDeadline(time.Time{})
	return tlsConn, nil
}

func (g *Guard) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return g.dialContextWithLocal(ctx, network, addr, nil)
}

func (g *Guard) dialContextWithLocal(ctx context.Context, network, addr string, localAddr net.Addr) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := g.resolveAndValidate(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second, LocalAddr: localAddr}
	var last error
	for _, ip := range ips {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			egress.Record(ctx, host)
			return conn, nil
		}
		last = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	if last == nil {
		last = errors.New("webhook host has no usable public address")
	}
	return nil, last
}
