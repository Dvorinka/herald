package apikey

import (
	"net/netip"
	"strings"
)

// MaxCIDRs caps the per-key allowlist size.
const MaxCIDRs = 16

// ParseCIDRs validates and canonicalizes a key's CIDR allowlist:
// each entry is a CIDR prefix or a bare IP (stored as its /32 or
// /128 host prefix), canonicalized to masked-prefix form. Empty
// input yields an empty (unrestricted) list.
func ParseCIDRs(values []string) ([]string, bool) {
	if len(values) > MaxCIDRs {
		return nil, false
	}
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			return nil, false
		}
		if strings.Contains(v, "/") {
			p, err := netip.ParsePrefix(v)
			if err != nil {
				return nil, false
			}
			p = p.Masked()
			if p.Addr().Is4In6() {
				p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
			}
			out = append(out, p.String())
			continue
		}
		addr, err := netip.ParseAddr(v)
		if err != nil {
			return nil, false
		}
		addr = addr.Unmap()
		out = append(out, netip.PrefixFrom(addr, addr.BitLen()).String())
	}
	return out, true
}

// IPAllowed reports whether ip falls in any canonical prefix in
// cidrs (as produced by ParseCIDRs). Entries that fail to parse
// never match (fail closed per entry).
func IPAllowed(cidrs []string, ip netip.Addr) bool {
	ip = ip.Unmap()
	for _, c := range cidrs {
		p, err := netip.ParsePrefix(c)
		if err != nil {
			continue
		}
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		if p.Contains(ip) {
			return true
		}
	}
	return false
}
