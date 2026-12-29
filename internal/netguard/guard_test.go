package netguard

import (
	"context"
	"net/http"
	"net/http/httptest"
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

func TestIPv4MappedIPv6Blocked(t *testing.T) {
	g := guardWithLookup(t, "", lookupIPs("::ffff:127.0.0.1"))
	for _, raw := range []string{"http://[::ffff:127.0.0.1]/hook", "http://mapped.example/hook"} {
		if err := g.ValidateURL(context.Background(), raw); err == nil {
			t.Errorf("%s accepted (IPv4-mapped loopback)", raw)
		}
	}
	g2 := guardWithLookup(t, "", lookupIPs("::ffff:10.0.0.8", "8.8.8.8"))
	if err := g2.ValidateURL(context.Background(), "http://mixed.example/hook"); err == nil {
		t.Fatal("mixed mapped-private + public accepted")
	}
	// Explicit allowlist for the mapped address admits it.
	g3 := guardWithLookup(t, "127.0.0.1", lookupIPs("::ffff:127.0.0.1"))
	if err := g3.ValidateURL(context.Background(), "http://[::ffff:127.0.0.1]/hook"); err != nil {
		t.Errorf("allowlisted mapped loopback rejected: %v", err)
	}
}

func TestMixedPublicPrivateAllowlistByHostAdmits(t *testing.T) {
	// Host explicitly allowlisted: mixed answers are operator-intended.
	g := guardWithLookup(t, "hooks.internal", lookupIPs("8.8.8.8", "10.0.0.8"))
	if err := g.ValidateURL(context.Background(), "http://hooks.internal/hook"); err != nil {
		t.Fatalf("host-allowlisted mixed destination rejected: %v", err)
	}
	// Prefix allowlist covering only the private answer also admits.
	g2 := guardWithLookup(t, "10.0.0.0/8", lookupIPs("8.8.8.8", "10.0.0.8"))
	if err := g2.ValidateURL(context.Background(), "http://mixed.example/hook"); err != nil {
		t.Fatalf("prefix-allowlisted mixed destination rejected: %v", err)
	}
}

func TestDialContextBlocksPrivate(t *testing.T) {
	g := guardWithLookup(t, "", lookupIPs("127.0.0.1"))
	if _, err := g.DialContext(context.Background(), "tcp", "example.com:993"); err == nil {
		t.Fatal("guarded dial to loopback answer succeeded")
	}
	// TLS dialer must fail before any handshake on a blocked answer.
	if _, err := g.DialTLSContext(context.Background(), "tcp", "example.com:993", nil); err == nil {
		t.Fatal("guarded TLS dial to loopback answer succeeded")
	}
}

func TestCheckRedirectRejectsUserinfoAndDowngrade(t *testing.T) {
	g := guardWithLookup(t, "", lookupIPs("8.8.8.8"))
	mkReq := func(raw string) *http.Request {
		req, err := http.NewRequest(http.MethodGet, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		return req
	}
	via := []*http.Request{mkReq("https://public.example/start")}
	if err := g.checkRedirect(mkReq("https://user:pass@public.example/next"), via); err == nil {
		t.Fatal("redirect with URL credentials accepted")
	}
	if err := g.checkRedirect(mkReq("http://public.example/next"), via); err == nil {
		t.Fatal("https->http redirect downgrade accepted")
	}
	if err := g.checkRedirect(mkReq("https://public.example/next"), via); err != nil {
		t.Fatalf("plain public redirect rejected: %v", err)
	}
	if err := g.checkRedirect(mkReq("ftp://public.example/next"), via); err == nil {
		t.Fatal("non-http redirect accepted")
	}
	// Private redirect target rejected by DNS policy.
	gPriv := guardWithLookup(t, "", lookupIPs("192.168.1.1"))
	if err := gPriv.checkRedirect(mkReq("https://internal.example/next"), via); err == nil {
		t.Fatal("redirect to private answer accepted")
	}
}

func TestHTTPClientNoRedirectsReturnsLastResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:1/evil", http.StatusFound)
	}))
	defer srv.Close()
	g, err := New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := g.HTTPClientNoRedirects(2 * time.Second).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want the 302 itself (no redirect followed)", resp.StatusCode)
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

func TestValidateURLRejectsAdditionalReservedRangesAndUserinfo(t *testing.T) {
	before := BlockedCount()
	g := guardWithLookup(t, "", lookupIPs("8.8.8.8"))
	for _, raw := range []string{
		"http://user:pass@8.8.8.8/hook",
		"http://192.88.99.1/hook",
		"http://[::127.0.0.1]/hook",
		"http://[::ffff:0:127.0.0.1]/hook",
		"http://[64:ff9b:1::1]/hook",
		"http://[100::1]/hook",
		"http://[fec0::1]/hook",
		"http://[2001:2::1]/hook",
	} {
		if err := g.ValidateURL(context.Background(), raw); err == nil {
			t.Errorf("%s accepted", raw)
		}
	}
	if got := BlockedCount(); got <= before {
		t.Fatalf("BlockedCount() = %d, want > %d", got, before)
	}
}

func TestCheckRedirectStripsSensitiveHeadersCrossOrigin(t *testing.T) {
	g := guardWithLookup(t, "", lookupIPs("8.8.8.8"))
	prev, err := http.NewRequest(http.MethodGet, "https://a.example/start", nil)
	if err != nil {
		t.Fatal(err)
	}
	mkReq := func(raw string) *http.Request {
		req, err := http.NewRequest(http.MethodGet, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, hdr := range sensitiveRedirectHeaders {
			req.Header.Set(hdr, "secret-value")
		}
		return req
	}

	// Same origin keeps headers.
	same := mkReq("https://a.example/next")
	if err := g.checkRedirect(same, []*http.Request{prev}); err != nil {
		t.Fatal(err)
	}
	if same.Header.Get("Authorization") != "secret-value" {
		t.Fatal("same-origin redirect stripped Authorization header")
	}

	// Cross origin strips sensitive headers.
	cross := mkReq("https://b.example/next")
	if err := g.checkRedirect(cross, []*http.Request{prev}); err != nil {
		t.Fatal(err)
	}
	for _, hdr := range sensitiveRedirectHeaders {
		if got := cross.Header.Get(hdr); got != "" {
			t.Fatalf("cross-origin redirect kept %s=%q", hdr, got)
		}
	}

	// A second hop that stays on the first redirect's origin must still
	// strip headers because net/http refills them from the initial request
	// (via[0]), not the previous hop.
	hop1, _ := http.NewRequest(http.MethodGet, "https://b.example/hop1", nil)
	hop2 := mkReq("https://b.example/hop2")
	if err := g.checkRedirect(hop2, []*http.Request{prev, hop1}); err != nil {
		t.Fatal(err)
	}
	for _, hdr := range sensitiveRedirectHeaders {
		if got := hop2.Header.Get(hdr); got != "" {
			t.Fatalf("second-hop cross-origin redirect kept %s=%q", hdr, got)
		}
	}

	// Explicit hop cap enforced by HTTPClientWithMaxRedirects.
	c := g.HTTPClientWithMaxRedirects(2*time.Second, 2)
	if err := c.CheckRedirect(mkReq("https://a.example/hop3"), []*http.Request{prev, prev}); err == nil {
		t.Fatal("redirect hop limit 2 was not enforced")
	}
}
