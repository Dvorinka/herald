package smtpd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/netip"
	"strings"

	"github.com/Dvorinka/herald/internal/mailproto/authres"
	"github.com/Dvorinka/herald/internal/mailproto/dkim"
	"github.com/Dvorinka/herald/internal/mailproto/dmarc"
	"golang.org/x/net/publicsuffix"

	"github.com/Dvorinka/herald/internal/dnscheck"
)

// AuthenticationResults is the outcome of live SPF/DKIM/DMARC evaluation for
// one inbound message. Values are the RFC results: spf may be
// pass|fail|softfail|neutral|none|temperror|permerror, dkim and dmarc
// downgrade permerror to fail/temperror respectively.
type AuthenticationResults struct {
	SPF         string
	DKIM        string
	DMARC       string
	SPFDomain   string   // envelope (or HELO, on null sender) domain evaluated
	DKIMDomains []string // domains with a passing signature
	FromDomain  string   // header From domain DMARC aligned against
}

// dnsLookup bundles the injectable resolvers an auth evaluation needs. Nil
// fields fall back to the shared dnscheck defaults (system resolver).
type dnsLookup struct {
	txt func(context.Context, string) ([]string, error)
	ip  func(context.Context, string) ([]net.IP, error)
	mx  func(context.Context, string) ([]*net.MX, error)
}

func (l dnsLookup) withDefaults() dnsLookup {
	if l.txt == nil {
		l.txt = dnscheck.LookupTXT
	}
	if l.ip == nil {
		l.ip = dnscheck.LookupIP
	}
	if l.mx == nil {
		l.mx = dnscheck.LookupMX
	}
	return l
}

// dnsKind classifies a resolver error: "" usable, "void" no such name/data,
// "temperror" temporary failure.
func dnsKind(err error) string {
	if err == nil {
		return ""
	}
	var de *net.DNSError
	if errors.As(err, &de) {
		if de.IsNotFound {
			return "void"
		}
		return "temperror"
	}
	return "temperror"
}

func qualifierResult(q byte) string {
	switch q {
	case '-':
		return "fail"
	case '~':
		return "softfail"
	case '?':
		return "neutral"
	default:
		return "pass"
	}
}

// --- SPF (RFC 7208, mechanisms ip4/ip6/a/mx/include/all/exists) ---

type spfEval struct {
	look dnsLookup
	ip   netip.Addr
}

const spfMaxLookups = 10
const spfMaxVoids = 2

// evalSPF evaluates the SPF policy for domain against the peer IP. lookups
// and voids are shared across include/redirect recursion (RFC 7208 §4.6.4).
func (e *spfEval) evalSPF(ctx context.Context, domain string, lookups, voids *int) string {
	domain = strings.TrimSuffix(strings.ToLower(domain), ".")
	if domain == "" {
		return "none"
	}
	*lookups++
	if *lookups > spfMaxLookups {
		return "permerror"
	}
	records, err := e.look.txt(ctx, domain)
	switch dnsKind(err) {
	case "void":
		*voids++
		if *voids > spfMaxVoids {
			return "permerror"
		}
		return "none"
	case "temperror":
		return "temperror"
	}
	var spf []string
	for _, r := range records {
		if r == "v=spf1" || strings.HasPrefix(r, "v=spf1 ") || strings.HasPrefix(r, "v=spf1\t") {
			spf = append(spf, r)
		}
	}
	if len(spf) == 0 {
		return "none"
	}
	if len(spf) > 1 {
		return "permerror"
	}
	redirect := ""
	for _, term := range strings.Fields(spf[0])[1:] {
		if name, value, ok := strings.Cut(term, "="); ok && !strings.ContainsAny(term, ":") {
			if strings.EqualFold(name, "redirect") {
				redirect = value
			}
			continue // exp= and unknown modifiers do not affect evaluation
		}
		result, matched, hard := e.evalMechanism(ctx, term, domain, lookups, voids)
		if hard != "" {
			return hard
		}
		if matched {
			return result
		}
	}
	if redirect != "" {
		// redirect replaces the (absent) default result; the recursive
		// call counts its own DNS lookup at entry.
		return e.evalSPF(ctx, redirect, lookups, voids)
	}
	return "neutral"
}

func (e *spfEval) evalMechanism(ctx context.Context, term, domain string, lookups, voids *int) (result string, matched bool, hard string) {
	q := byte('+')
	rest := term
	if c := rest[0]; c == '+' || c == '-' || c == '~' || c == '?' {
		q, rest = c, rest[1:]
	}
	res := qualifierResult(q)
	name := rest
	if i := strings.IndexAny(rest, ":/"); i >= 0 {
		// handled per-mechanism below; keep full arg from the separator
		name = rest[:i]
	}
	switch strings.ToLower(name) {
	case "all":
		if rest != "all" {
			return "", false, "permerror"
		}
		return res, true, ""
	case "ip4", "ip6":
		addrPart, _ := strings.CutPrefix(rest, name+":")
		addrPart, cidrPart, _ := strings.Cut(addrPart, "/")
		matched, ok := e.ipIn(addrPart, cidrPart, strings.ToLower(name) == "ip6")
		if !ok {
			return "", false, "permerror"
		}
		if !matched {
			return "", false, ""
		}
		return res, true, ""
	case "a", "mx", "exists":
		mech := strings.ToLower(name)
		target, cidrSpec := domain, ""
		hasColon, hasCIDR := false, false
		remainder := rest[len(name):]
		if strings.HasPrefix(remainder, ":") {
			hasColon = true
			after := remainder[1:]
			if idx := strings.Index(after, "/"); idx >= 0 {
				target, cidrSpec, hasCIDR = after[:idx], after[idx:], true
			} else {
				target = after
			}
			if target == "" {
				return "", false, "permerror"
			}
		} else if strings.HasPrefix(remainder, "/") {
			cidrSpec, hasCIDR = remainder, true
		} else if remainder != "" {
			return "", false, "permerror"
		}
		if mech == "exists" {
			// RFC 7208 §5.7: exists requires a domain-spec and takes no CIDR mask.
			if !hasColon || hasCIDR {
				return "", false, "permerror"
			}
			cidrSpec = ""
		}
		v4Bits, v6Bits, ok := parseDualCIDR(cidrSpec)
		if !ok {
			return "", false, "permerror"
		}
		if hard := e.countLookup(lookups); hard != "" {
			return "", false, hard
		}
		ips, kind := e.resolveMechanismAddrs(ctx, mech, target)
		switch kind {
		case "temperror":
			return "", false, "temperror"
		case "void":
			*voids++
			if *voids > spfMaxVoids {
				return "", false, "permerror"
			}
			return "", false, ""
		}
		for _, cand := range ips {
			if e.addrMatches(cand, v4Bits, v6Bits) {
				return res, true, ""
			}
		}
		return "", false, ""
	case "include":
		if !strings.HasPrefix(rest, "include:") {
			return "", false, "permerror"
		}
		target := rest[len("include:"):]
		if target == "" {
			return "", false, "permerror"
		}
		// evalSPF counts this DNS lookup at entry.
		switch inner := e.evalSPF(ctx, target, lookups, voids); inner {
		case "pass":
			return res, true, ""
		case "temperror", "permerror":
			return "", false, inner
		default: // fail, softfail, neutral, none: no match, keep going
			return "", false, ""
		}
	case "ptr":
		return "", false, "permerror" // deprecated (RFC 7208 §5.5); refuse
	default:
		return "", false, "permerror"
	}
}

// countLookup enforces the 10-DNS-lookup cap for a/mx/exists mechanisms.
// It returns "permerror" past the cap.
func (e *spfEval) countLookup(lookups *int) string {
	*lookups++
	if *lookups > spfMaxLookups {
		return "permerror"
	}
	return ""
}

func (e *spfEval) resolveMechanismAddrs(ctx context.Context, mech, target string) ([]netip.Addr, string) {
	target = strings.TrimSuffix(strings.ToLower(target), ".")
	var hosts []string
	switch mech {
	case "a", "exists":
		hosts = []string{target}
	case "mx":
		mxs, err := e.look.mx(ctx, target)
		switch dnsKind(err) {
		case "void":
			return nil, "void"
		case "temperror":
			return nil, "temperror"
		}
		if len(mxs) == 0 {
			return nil, "void"
		}
		if len(mxs) > 10 {
			mxs = mxs[:10]
		}
		for _, m := range mxs {
			hosts = append(hosts, m.Host)
		}
	}
	var out []netip.Addr
	for _, h := range hosts {
		ips, err := e.look.ip(ctx, h)
		switch dnsKind(err) {
		case "temperror":
			return nil, "temperror"
		case "void":
			continue
		}
		for _, ip := range ips {
			if a, ok := netipx(ip); ok {
				out = append(out, a)
			}
		}
	}
	if len(out) == 0 {
		return nil, "void"
	}
	return out, ""
}

func netipx(ip net.IP) (netip.Addr, bool) {
	a, ok := netip.AddrFromSlice(ip)
	return a.Unmap(), ok
}

// ipIn reports whether the peer IP falls inside an ip4/ip6 mechanism value.
// The second result is false on a malformed mechanism (permerror upstream).
// A family mismatch is a plain non-match.
func (e *spfEval) ipIn(value, cidr string, v6 bool) (bool, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(value))
	if err != nil {
		return false, false
	}
	addr = addr.Unmap()
	if addr.Is6() != v6 {
		return false, true
	}
	bits := 32
	if v6 {
		bits = 128
	}
	if cidr != "" {
		n, err := parseCIDRLen(cidr, bits)
		if err != nil {
			return false, false
		}
		bits = n
	}
	return netip.PrefixFrom(addr, bits).Masked().Contains(e.ip), true
}

func parseCIDRLen(s string, max int) (int, error) {
	if s == "" {
		return 0, fmt.Errorf("empty cidr length")
	}
	// RFC 7208 §5.6 allows only "0" or non-zero leading digits (no "00" or "024").
	if len(s) > 1 && s[0] == '0' {
		return 0, fmt.Errorf("leading zero in cidr length %q", s)
	}
	maxDigits := 2
	if max >= 100 {
		maxDigits = 3
	}
	if len(s) > maxDigits {
		return 0, fmt.Errorf("cidr length %q out of range", s)
	}
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("invalid cidr length %q", s)
		}
		n = n*10 + int(c-'0')
	}
	if n < 0 || n > max {
		return 0, fmt.Errorf("cidr length %q out of range", s)
	}
	return n, nil
}

// parseDualCIDR parses an SPF a/mx dual-CIDR mask (RFC 7208 §5.3/§5.4):
// "/24", "//64" or "/24//64". Empty spec means the defaults (32 for IPv4,
// 128 for IPv6). ok is false on a malformed or out-of-range mask (permerror
// upstream): extra or single-second slashes, an empty trailing "//", or a
// length outside 0..32 (v4) / 0..128 (v6).
func parseDualCIDR(spec string) (v4Bits, v6Bits int, ok bool) {
	v4Bits, v6Bits = 32, 128
	if spec == "" {
		return v4Bits, v6Bits, true
	}
	if !strings.HasPrefix(spec, "/") {
		return 0, 0, false
	}
	rest := spec[1:]
	if rest == "" {
		return 0, 0, false
	}
	if strings.HasPrefix(rest, "/") {
		v6Part := rest[1:]
		if v6Part == "" || strings.Contains(v6Part, "/") {
			return 0, 0, false
		}
		n, err := parseCIDRLen(v6Part, 128)
		if err != nil {
			return 0, 0, false
		}
		return 32, n, true
	}
	if strings.Contains(rest, "//") {
		parts := strings.Split(rest, "//")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" ||
			strings.Contains(parts[0], "/") || strings.Contains(parts[1], "/") {
			return 0, 0, false
		}
		v4n, err := parseCIDRLen(parts[0], 32)
		if err != nil {
			return 0, 0, false
		}
		v6n, err := parseCIDRLen(parts[1], 128)
		if err != nil {
			return 0, 0, false
		}
		return v4n, v6n, true
	}
	if strings.Contains(rest, "/") {
		return 0, 0, false
	}
	n, err := parseCIDRLen(rest, 32)
	if err != nil {
		return 0, 0, false
	}
	return n, 128, true
}

func (e *spfEval) addrMatches(cand netip.Addr, v4Bits, v6Bits int) bool {
	if cand.Is4() != e.ip.Is4() {
		return false
	}
	bits := v4Bits
	if !cand.Is4() {
		bits = v6Bits
	}
	if bits < 0 || bits > cand.BitLen() {
		return false
	}
	return netip.PrefixFrom(cand, bits).Masked().Contains(e.ip)
}

// verifySPF evaluates SPF for peer ip and the envelope domain. A null
// reverse-path falls back to the HELO domain (RFC 7208 §2.1/§2.4).
func verifySPF(ctx context.Context, look dnsLookup, ipStr, mailFrom, helo string) (string, string) {
	domain := ""
	if mailFrom != "" {
		if addr, err := mail.ParseAddress(mailFrom); err == nil {
			if _, d, ok := strings.Cut(addr.Address, "@"); ok {
				domain = d
			}
		}
	}
	if domain == "" {
		domain = helo
	}
	domain = strings.TrimSuffix(strings.ToLower(domain), ".")
	ip, err := netip.ParseAddr(strings.TrimSpace(ipStr))
	if err != nil || domain == "" {
		return "none", domain
	}
	ev := &spfEval{look: look.withDefaults(), ip: ip.Unmap()}
	lookups, voids := 0, 0
	return ev.evalSPF(ctx, domain, &lookups, &voids), domain
}

// --- DKIM ---

func hasDKIMSignature(raw []byte) bool {
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(strings.ToLower(line), "dkim-signature:") {
			return true
		}
	}
	return false
}

// verifyDKIMLive verifies signatures on the raw message. It returns the
// Authentication-Results value and the domains of passing signatures.
func verifyDKIMLive(ctx context.Context, look dnsLookup, raw []byte) (string, []string) {
	if !hasDKIMSignature(raw) {
		return "none", nil
	}
	look = look.withDefaults()
	opts := &dkim.VerifyOptions{
		LookupTXT: func(domain string) ([]string, error) { return look.txt(ctx, domain) },
	}
	verifications, err := dkim.VerifyWithOptions(bytes.NewReader(raw), opts)
	if err != nil {
		if dkim.IsTempFail(err) {
			return "temperror", nil
		}
		return "fail", nil
	}
	var domains []string
	for _, v := range verifications {
		if v.Err == nil {
			domains = append(domains, strings.ToLower(v.Domain))
		}
	}
	if len(domains) > 0 {
		return "pass", domains
	}
	for _, v := range verifications {
		if v.Err != nil && dkim.IsTempFail(v.Err) {
			return "temperror", nil
		}
	}
	return "fail", nil
}

// --- DMARC ---

func orgDomain(domain string) string {
	domain = strings.TrimSuffix(strings.ToLower(domain), ".")
	if domain == "" {
		return ""
	}
	org, err := publicsuffix.EffectiveTLDPlusOne(domain)
	if err != nil {
		return domain
	}
	return org
}

func dmarcAligned(authDomain, fromDomain string, mode dmarc.AlignmentMode) bool {
	authDomain = strings.TrimSuffix(strings.ToLower(authDomain), ".")
	fromDomain = strings.TrimSuffix(strings.ToLower(fromDomain), ".")
	if authDomain == "" || fromDomain == "" {
		return false
	}
	if mode == dmarc.AlignmentStrict {
		return authDomain == fromDomain
	}
	return orgDomain(authDomain) == orgDomain(fromDomain)
}

func headerFromDomain(raw []byte) string {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return ""
	}
	addrs, err := msg.Header.AddressList("From")
	if err != nil || len(addrs) == 0 {
		return ""
	}
	_, domain, ok := strings.Cut(addrs[0].Address, "@")
	if !ok {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(domain), ".")
}

// verifyDMARCLive looks up the From domain's DMARC policy and checks
// relaxed/strict SPF and DKIM alignment.
func verifyDMARCLive(ctx context.Context, look dnsLookup, raw []byte, res AuthenticationResults) string {
	look = look.withDefaults()
	from := res.FromDomain
	if from == "" {
		return "none"
	}
	lookup := func(domain string) (*dmarc.Record, error) {
		return dmarc.LookupWithOptions(domain, &dmarc.LookupOptions{
			LookupTXT: func(d string) ([]string, error) { return look.txt(ctx, d) },
		})
	}
	rec, err := lookup(from)
	if errors.Is(err, dmarc.ErrNoPolicy) {
		// RFC 7489 §6.6.3: a subdomain with no policy of its own inherits
		// the organizational domain's policy.
		org := orgDomain(from)
		if org == "" || org == from {
			return "none"
		}
		rec, err = lookup(org)
		if errors.Is(err, dmarc.ErrNoPolicy) {
			return "none"
		}
	}
	if err != nil || rec == nil {
		return "temperror"
	}
	if res.SPF == "pass" && dmarcAligned(res.SPFDomain, from, rec.SPFAlignment) {
		return "pass"
	}
	for _, d := range res.DKIMDomains {
		if dmarcAligned(d, from, rec.DKIMAlignment) {
			return "pass"
		}
	}
	return "fail"
}

// verifyAuthLive runs SPF, DKIM and DMARC against the raw message.
func verifyAuthLive(ctx context.Context, look dnsLookup, ipStr, mailFrom, helo string, raw []byte) AuthenticationResults {
	spf, spfDomain := verifySPF(ctx, look, ipStr, mailFrom, helo)
	dkimRes, dkimDomains := verifyDKIMLive(ctx, look, raw)
	res := AuthenticationResults{
		SPF: spf, DKIM: dkimRes, SPFDomain: spfDomain,
		DKIMDomains: dkimDomains, FromDomain: headerFromDomain(raw),
	}
	res.DMARC = verifyDMARCLive(ctx, look, raw, res)
	return res
}

// header renders the Authentication-Results value (without the header name).
func (r AuthenticationResults) header(domain string) string {
	if domain == "" {
		domain = "herald"
	}
	return authres.Format(domain,
		authres.Result{Method: "spf", Result: r.SPF},
		authres.Result{Method: "dkim", Result: r.DKIM},
		authres.Result{Method: "dmarc", Result: r.DMARC},
	)
}
