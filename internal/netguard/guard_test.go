package netguard

import (
	"context"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func lookupIPs(ips ...string) lookupFunc {
	return func(context.Context, string) ([]netip.Addr, error) {
		out := make([]netip.Addr, 0, len(ips))
		for _, ip := range ips {
			out = append(out, netip.MustParseAddr(ip))
		}
		return out, nil
	}
}

func guardWithLookup(t *testing.T, allowlist string, lookup lookupFunc) *Guard {
	t.Helper()
	g, err := New(allowlist)
	if err != nil {
		t.Fatal(err)
	}
	g.lookup = lookup
	return g
}

func TestValidateURLRejectsPrivateAndLocalDestinations(t *testing.T) {
	g := guardWithLookup(t, "", lookupIPs("127.0.0.1"))
	for _, raw := range []string{
		"http://127.0.0.1/hook",
		"http://localhost/hook",
		"http://10.0.0.8/hook",
		"http://172.16.0.8/hook",
		"http://192.168.1.8/hook",
		"http://169.254.169.254/latest/meta-data",
		"http://100.64.0.1/hook",
		"http://[::1]/hook",
		"http://[fd00::1]/hook",
		"http://[fe80::1]/hook",
		"http://0.0.0.0/hook",
		"http://203.0.113.1/hook",
		"http://[64:ff9b::a9fe:a9fe]/hook",
		"http://[2002:a9fe:a9fe::]/hook",
	} {
		if err := g.ValidateURL(context.Background(), raw); err == nil {
			t.Errorf("%s accepted", raw)
		}
	}
}

func TestValidateURLAcceptsPublicDestinations(t *testing.T) {
	g := guardWithLookup(t, "", lookupIPs("8.8.8.8", "2001:4860:4860::8888"))
	for _, raw := range []string{
		"http://8.8.8.8/hook",
		"https://public.example/hook",
		"https://[2001:4860:4860::8888]/hook",
	} {
		if err := g.ValidateURL(context.Background(), raw); err != nil {
			t.Errorf("%s rejected: %v", raw, err)
		}
	}
}

func TestPrivateAllowlistIsExplicit(t *testing.T) {
	for _, tc := range []struct {
		allowlist string
		url       string
		ips       []string
	}{
		{"127.0.0.1", "http://127.0.0.1/hook", nil},
		{"10.0.0.0/8", "http://10.0.0.8/hook", nil},
		{"hooks.internal", "http://hooks.internal/hook", []string{"172.18.0.4"}},
	} {
		g := guardWithLookup(t, tc.allowlist, lookupIPs(tc.ips...))
		if err := g.ValidateURL(context.Background(), tc.url); err != nil {
			t.Errorf("%s with allowlist %q rejected: %v", tc.url, tc.allowlist, err)
		}
	}
}

func TestOnePrivateAnswerRejectsTheWholeDestination(t *testing.T) {
	g := guardWithLookup(t, "", lookupIPs("8.8.8.8", "10.0.0.8"))
	if err := g.ValidateURL(context.Background(), "https://mixed.example/hook"); err == nil {
		t.Fatal("destination with public and private answers accepted")
	}
}

func TestDialRevalidatesDNSAtConnectionTime(t *testing.T) {
	g, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	g.lookup = func(context.Context, string) ([]netip.Addr, error) {
		calls++
		if calls == 1 {
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	if err := g.ValidateURL(context.Background(), "http://rebinding.example/hook"); err != nil {
		t.Fatalf("first public answer rejected: %v", err)
	}
	_, err = g.HTTPClient(2 * time.Second).Get("http://rebinding.example/hook")
	if err == nil {
		t.Fatal("rebinding to loopback reached the dialer")
	}
	if !strings.Contains(err.Error(), "private, local or non-public") {
		t.Fatalf("rebinding error does not name the block: %v", err)
	}
}

func TestInvalidNewInputs(t *testing.T) {
	if _, err := New("bad/entry"); err == nil {
		t.Fatal("bad allowlist entry accepted")
	}
	g := guardWithLookup(t, "", lookupIPs("8.8.8.8"))
	for _, raw := range []string{"file:///etc/passwd", "http:///missing-host", "https://"} {
		if err := g.ValidateURL(context.Background(), raw); err == nil {
			t.Errorf("%s accepted", raw)
		}
	}
}

func TestLookupSystemConvertsNetIP(t *testing.T) {
	ips, err := lookupSystem(context.Background(), "localhost")
	if err != nil || len(ips) == 0 {
		t.Fatalf("localhost lookup: %v %v", ips, err)
	}
	for _, ip := range ips {
		if !blocked(ip) {
			t.Fatalf("localhost resolved to non-local address %s", ip)
		}
	}
}
