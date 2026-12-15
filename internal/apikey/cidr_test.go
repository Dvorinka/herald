package apikey

import (
	"net/netip"
	"testing"
)

func TestParseCIDRs(t *testing.T) {
	out, ok := ParseCIDRs([]string{"203.0.113.7", "198.51.100.9/24", "2001:db8::1", " 10.0.0.0/8 "})
	if !ok {
		t.Fatal("valid CIDRs rejected")
	}
	want := []string{"203.0.113.7/32", "198.51.100.0/24", "2001:db8::1/128", "10.0.0.0/8"}
	if len(out) != len(want) {
		t.Fatalf("ParseCIDRs = %v, want %v", out, want)
	}
	for i := range want {
		if out[i] != want[i] {
			t.Fatalf("ParseCIDRs[%d] = %q, want %q (all: %v)", i, out[i], want[i], out)
		}
	}
	for _, bad := range [][]string{{"not-an-ip"}, {"10.0.0.0/33"}, {"10.0.0.0/", "10.0.0.1"}} {
		if _, ok := ParseCIDRs(bad); ok {
			t.Fatalf("ParseCIDRs(%v) accepted, want rejection", bad)
		}
	}
	many := make([]string, MaxCIDRs+1)
	for i := range many {
		many[i] = "10.0.0.1"
	}
	if _, ok := ParseCIDRs(many); ok {
		t.Fatal("over-limit CIDR list accepted")
	}
	if out, ok := ParseCIDRs(nil); !ok || len(out) != 0 {
		t.Fatalf("nil input: %v %v", out, ok)
	}
}

func TestIPAllowed(t *testing.T) {
	cidrs := []string{"203.0.113.0/24", "2001:db8::/32"}
	for ip, want := range map[string]bool{
		"203.0.113.9":  true,
		"203.0.114.9":  false,
		"198.51.100.1": false,
		"2001:db8::5":  true,
		"2001:db9::5":  false,
	} {
		addr := netip.MustParseAddr(ip)
		if got := IPAllowed(cidrs, addr); got != want {
			t.Fatalf("IPAllowed(%s) = %v, want %v", ip, got, want)
		}
	}
	if IPAllowed(cidrs, netip.MustParseAddr("203.0.113.9")) != true {
		t.Fatal("in-range IPv4 rejected")
	}
	// Unparseable stored entries never match (fail closed per entry).
	if IPAllowed([]string{"garbage"}, netip.MustParseAddr("203.0.113.9")) {
		t.Fatal("garbage CIDR matched")
	}
}
