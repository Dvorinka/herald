package smtpd

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/mailproto/dkim"

	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type fakeDNS struct {
	txt map[string][]string
	ips map[string][]net.IP
	mxs map[string][]*net.MX
	err map[string]error
}

func (f fakeDNS) lookup() dnsLookup {
	return dnsLookup{
		txt: func(_ context.Context, name string) ([]string, error) {
			if err, ok := f.err[name]; ok {
				return nil, err
			}
			if v, ok := f.txt[name]; ok {
				return v, nil
			}
			return nil, &net.DNSError{IsNotFound: true, Name: name}
		},
		ip: func(_ context.Context, name string) ([]net.IP, error) {
			if err, ok := f.err[name]; ok {
				return nil, err
			}
			if v, ok := f.ips[name]; ok {
				return v, nil
			}
			return nil, &net.DNSError{IsNotFound: true, Name: name}
		},
		mx: func(_ context.Context, name string) ([]*net.MX, error) {
			if v, ok := f.mxs[name]; ok {
				return v, nil
			}
			return nil, &net.DNSError{IsNotFound: true, Name: name}
		},
	}
}

func TestSPFPassFailSoftfail(t *testing.T) {
	peer := "192.0.2.10"
	cases := []struct{ name, record, want string }{
		{"pass ip4", "v=spf1 ip4:192.0.2.10 -all", "pass"},
		{"pass ip4 cidr", "v=spf1 ip4:192.0.2.0/24 -all", "pass"},
		{"fail", "v=spf1 ip4:192.0.2.99 -all", "fail"},
		{"softfail", "v=spf1 ip4:192.0.2.99 ~all", "softfail"},
		{"neutral", "v=spf1 ip4:192.0.2.99 ?all", "neutral"},
		{"no match no all", "v=spf1 ip4:192.0.2.99", "neutral"},
		{"qualifier on ip4", "v=spf1 -ip4:192.0.2.10 ~all", "fail"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			look := fakeDNS{txt: map[string][]string{"example.com": {tc.record}}}.lookup()
			got, domain := verifySPF(context.Background(), look, peer, "sender@example.com", "helo.example")
			if got != tc.want || domain != "example.com" {
				t.Fatalf("spf=%s domain=%s, want %s/example.com", got, domain, tc.want)
			}
		})
	}
}

func TestSPFNoneAndTempError(t *testing.T) {
	look := fakeDNS{txt: map[string][]string{}}.lookup()
	if got, _ := verifySPF(context.Background(), look, "192.0.2.10", "sender@example.com", "helo.example"); got != "none" {
		t.Fatalf("no record: spf=%s, want none", got)
	}
	look = fakeDNS{err: map[string]error{"example.com": &net.DNSError{IsTemporary: true}}}.lookup()
	if got, _ := verifySPF(context.Background(), look, "192.0.2.10", "sender@example.com", "helo.example"); got != "temperror" {
		t.Fatalf("temp dns: spf=%s, want temperror", got)
	}
	// Null reverse-path falls back to the HELO domain.
	look = fakeDNS{txt: map[string][]string{"helo.example": {"v=spf1 ip4:192.0.2.10 -all"}}}.lookup()
	if got, domain := verifySPF(context.Background(), look, "192.0.2.10", "", "helo.example"); got != "pass" || domain != "helo.example" {
		t.Fatalf("helo fallback: spf=%s domain=%s, want pass/helo.example", got, domain)
	}
}

func TestSPFIncludeAndLookupCap(t *testing.T) {
	look := fakeDNS{txt: map[string][]string{
		"example.com":      {"v=spf1 include:_spf.example.net -all"},
		"_spf.example.net": {"v=spf1 ip4:192.0.2.10 -all"},
	}}.lookup()
	if got, _ := verifySPF(context.Background(), look, "192.0.2.10", "sender@example.com", "helo.example"); got != "pass" {
		t.Fatalf("include pass: spf=%s, want pass", got)
	}

	// A chain of 12 includes must trip the 10-lookup cap as permerror,
	// never as a pass from the record at the end.
	txt := map[string][]string{}
	for i := 0; i < 12; i++ {
		txt[fmt.Sprintf("d%d.example", i)] = []string{fmt.Sprintf("v=spf1 include:d%d.example -all", i+1)}
	}
	txt["d12.example"] = []string{"v=spf1 ip4:192.0.2.10 -all"}
	look = fakeDNS{txt: txt}.lookup()
	if got, _ := verifySPF(context.Background(), look, "192.0.2.10", "sender@d0.example", "helo.example"); got != "permerror" {
		t.Fatalf("include cap: spf=%s, want permerror", got)
	}
}

func TestSPFAAndMXMechanisms(t *testing.T) {
	look := fakeDNS{
		txt: map[string][]string{
			"a.example":  {"v=spf1 a -all"},
			"mx.example": {"v=spf1 mx -all"},
		},
		ips: map[string][]net.IP{
			"a.example":       {net.ParseIP("192.0.2.10")},
			"mail.mx.example": {net.ParseIP("192.0.2.10")},
		},
		mxs: map[string][]*net.MX{"mx.example": {{Host: "mail.mx.example", Pref: 10}}},
	}.lookup()
	if got, _ := verifySPF(context.Background(), look, "192.0.2.10", "s@a.example", "helo.example"); got != "pass" {
		t.Fatalf("a mechanism: spf=%s, want pass", got)
	}
	if got, _ := verifySPF(context.Background(), look, "192.0.2.10", "s@mx.example", "helo.example"); got != "pass" {
		t.Fatalf("mx mechanism: spf=%s, want pass", got)
	}
	if got, _ := verifySPF(context.Background(), look, "192.0.2.99", "s@a.example", "helo.example"); got != "fail" {
		t.Fatalf("a mechanism mismatch: spf=%s, want fail", got)
	}
}

func signForTest(t *testing.T, domain, selector string) ([]byte, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte("From: Sender <sender@" + domain + ">\r\n" +
		"To: Anyone <anyone@in.example>\r\n" +
		"Subject: signed\r\n" +
		"\r\nHello.\r\n")
	var signed bytes.Buffer
	if err := dkim.Sign(&signed, bytes.NewReader(raw), &dkim.SignOptions{Domain: domain, Selector: selector, Signer: key}); err != nil {
		t.Fatal(err)
	}
	return signed.Bytes(), key
}

func TestDKIMValidAndTampered(t *testing.T) {
	signed, key := signForTest(t, "example.com", "sel1")
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	txt := "v=DKIM1; k=rsa; p=" + base64.StdEncoding.EncodeToString(pubDER)
	look := fakeDNS{txt: map[string][]string{"sel1._domainkey.example.com": {txt}}}.lookup()

	res, domains := verifyDKIMLive(context.Background(), look, signed)
	if res != "pass" || len(domains) != 1 || domains[0] != "example.com" {
		t.Fatalf("valid dkim: res=%s domains=%v, want pass/[example.com]", res, domains)
	}

	tampered := bytes.Replace(signed, []byte("Hello."), []byte("Forged"), 1)
	if res, _ := verifyDKIMLive(context.Background(), look, tampered); res != "fail" {
		// Body hash fails: verification reports a failed signature.
		t.Fatalf("tampered dkim: res=%s, want fail", res)
	}

	if res, _ := verifyDKIMLive(context.Background(), look, []byte("From: a@b.example\r\n\r\nx\r\n")); res != "none" {
		t.Fatalf("unsigned: res=%s, want none", res)
	}
}

func TestDMARCAlignedUnalignedStrictAndNone(t *testing.T) {
	raw := []byte("From: Sender <sender@example.com>\r\nTo: a@in.example\r\nSubject: x\r\n\r\nbody\r\n")
	base := func(spfRecord, dmarcRecord string, mailFrom string) AuthenticationResults {
		txt := map[string][]string{}
		if spfRecord != "" {
			txt["example.com"] = []string{spfRecord}
			txt["sub.example.com"] = []string{spfRecord}
			txt["other.com"] = []string{spfRecord}
		}
		if dmarcRecord != "" {
			txt["_dmarc.example.com"] = []string{dmarcRecord}
		}
		return verifyAuthLive(context.Background(), fakeDNS{txt: txt}.lookup(), "192.0.2.10", mailFrom, "helo.example", raw)
	}

	// SPF pass aligned (relaxed default) -> dmarc pass.
	res := base("v=spf1 ip4:192.0.2.10 -all", "v=DMARC1; p=none;", "sender@example.com")
	if res.SPF != "pass" || res.DMARC != "pass" {
		t.Fatalf("aligned: %+v, want spf=pass dmarc=pass", res)
	}
	// SPF passes for another organization, DKIM absent -> dmarc fail.
	res = base("v=spf1 ip4:192.0.2.10 -all", "v=DMARC1; p=none;", "sender@other.com")
	if res.DMARC != "fail" {
		t.Fatalf("unaligned: %+v, want dmarc=fail", res)
	}
	// Strict SPF alignment rejects a subdomain envelope domain.
	res = base("v=spf1 ip4:192.0.2.10 -all", "v=DMARC1; p=none; aspf=s;", "sender@sub.example.com")
	if res.DMARC != "fail" {
		t.Fatalf("strict: %+v, want dmarc=fail", res)
	}
	// Relaxed (default) accepts the same subdomain.
	res = base("v=spf1 ip4:192.0.2.10 -all", "v=DMARC1; p=none;", "sender@sub.example.com")
	if res.DMARC != "pass" {
		t.Fatalf("relaxed subdomain: %+v, want dmarc=pass", res)
	}
	// No DMARC record -> none.
	res = base("v=spf1 ip4:192.0.2.10 -all", "", "sender@example.com")
	if res.DMARC != "none" {
		t.Fatalf("no policy: %+v, want dmarc=none", res)
	}
}

func TestDMARCPublicSuffixOrgAndOrgFallback(t *testing.T) {
	// orgDomain must use the public-suffix list: a.co.uk and b.co.uk are
	// different organizations, while mail.a.co.uk belongs to a.co.uk.
	for domain, want := range map[string]string{
		"a.co.uk":         "a.co.uk",
		"b.co.uk":         "b.co.uk",
		"mail.a.co.uk":    "a.co.uk",
		"example.com":     "example.com",
		"sub.example.com": "example.com",
	} {
		if got := orgDomain(domain); got != want {
			t.Fatalf("orgDomain(%q)=%q, want %q", domain, got, want)
		}
	}

	eval := func(fromDomain, mailFromDomain string, txt map[string][]string) AuthenticationResults {
		raw := []byte("From: Sender <sender@" + fromDomain + ">\r\nTo: a@in.example\r\nSubject: x\r\n\r\nbody\r\n")
		return verifyAuthLive(context.Background(), fakeDNS{txt: txt}.lookup(), "192.0.2.10", "sender@"+mailFromDomain, "helo.example", raw)
	}

	// Relaxed DMARC: b.co.uk does not align with a.co.uk (last-two-labels
	// would wrongly call both "co.uk" and pass).
	res := eval("a.co.uk", "b.co.uk", map[string][]string{
		"b.co.uk":        {"v=spf1 ip4:192.0.2.10 -all"},
		"_dmarc.a.co.uk": {"v=DMARC1; p=none;"},
	})
	if res.SPF != "pass" || res.DMARC != "fail" {
		t.Fatalf("a.co.uk vs b.co.uk: %+v, want spf=pass dmarc=fail", res)
	}

	// Relaxed DMARC: mail.a.co.uk aligns with a.co.uk.
	res = eval("a.co.uk", "mail.a.co.uk", map[string][]string{
		"mail.a.co.uk":   {"v=spf1 ip4:192.0.2.10 -all"},
		"_dmarc.a.co.uk": {"v=DMARC1; p=none;"},
	})
	if res.SPF != "pass" || res.DMARC != "pass" {
		t.Fatalf("mail.a.co.uk vs a.co.uk: %+v, want spf=pass dmarc=pass", res)
	}

	// RFC 7489 §6.6.3: sub.example.com has no policy of its own and
	// inherits _dmarc.example.com, so an aligned SPF pass is a DMARC pass
	// (not "none").
	res = eval("sub.example.com", "sub.example.com", map[string][]string{
		"sub.example.com":    {"v=spf1 ip4:192.0.2.10 -all"},
		"_dmarc.example.com": {"v=DMARC1; p=none;"},
	})
	if res.SPF != "pass" || res.DMARC != "pass" {
		t.Fatalf("org fallback: %+v, want spf=pass dmarc=pass", res)
	}
}

func TestParseDualCIDRAndSPFADualCIDR(t *testing.T) {
	for _, tc := range []struct {
		spec   string
		v4, v6 int
		ok     bool
	}{
		{"", 32, 128, true},
		{"/24", 24, 128, true},
		{"//64", 32, 64, true},
		{"/24//64", 24, 64, true},
		{"/0", 0, 128, true},
		{"//0", 32, 0, true},
		{"/32", 32, 128, true},
		{"//128", 32, 128, true},
		{"/", 0, 0, false},
		{"//", 0, 0, false},
		{"/24/", 0, 0, false},
		{"/24//", 0, 0, false},
		{"/24/64", 0, 0, false},
		{"/24//64/extra", 0, 0, false},
		{"/33", 0, 0, false},
		{"//129", 0, 0, false},
		{"/24//129", 0, 0, false},
		{"/33//64", 0, 0, false},
		{"/024", 0, 0, false},
		{"//064", 0, 0, false},
		{"/00", 0, 0, false},
		{"/99999999999999999999999999", 0, 0, false},
		{"//99999999999999999999999999", 0, 0, false},
		{"/abc", 0, 0, false},
		{"24", 0, 0, false},
	} {
		v4, v6, ok := parseDualCIDR(tc.spec)
		if ok != tc.ok || (ok && (v4 != tc.v4 || v6 != tc.v6)) {
			t.Fatalf("parseDualCIDR(%q)=(%d,%d,%v), want (%d,%d,%v)", tc.spec, v4, v6, ok, tc.v4, tc.v6, tc.ok)
		}
	}

	// a/24//64: IPv4 is widened to /24, IPv6 only to /64.
	lookFor := func(record string, ips map[string][]net.IP, mxs map[string][]*net.MX) dnsLookup {
		return fakeDNS{
			txt: map[string][]string{"dual.example": {record}, "dualmx.example": {record}},
			ips: ips, mxs: mxs,
		}.lookup()
	}
	v4AndV6 := map[string][]net.IP{
		"dual.example":        {net.ParseIP("192.0.2.10"), net.ParseIP("2001:db8::1")},
		"mail.dualmx.example": {net.ParseIP("192.0.2.10"), net.ParseIP("2001:db8::1")},
	}
	mxMap := map[string][]*net.MX{"dualmx.example": {{Host: "mail.dualmx.example", Pref: 10}}}

	cases := []struct{ name, record, peer, from, want string }{
		{"v6 same /24 different /64 rejected", "v=spf1 a/24//64 -all", "2001:db8:1::1", "s@dual.example", "fail"},
		{"v6 same /64 passes", "v=spf1 a/24//64 -all", "2001:db8::99", "s@dual.example", "pass"},
		{"v4 same /24 passes dual", "v=spf1 a/24//64 -all", "192.0.2.99", "s@dual.example", "pass"},
		{"a//64 v6 same /64 passes", "v=spf1 a//64 -all", "2001:db8::99", "s@dual.example", "pass"},
		{"a//64 keeps v4 /32", "v=spf1 a//64 -all", "192.0.2.99", "s@dual.example", "fail"},
		{"a//64 v4 exact passes", "v=spf1 a//64 -all", "192.0.2.10", "s@dual.example", "pass"},
		{"mx/24 v6 not widened past /128", "v=spf1 mx/24 -all", "2001:db8::99", "s@dualmx.example", "fail"},
		{"mx/24 v4 /24 passes", "v=spf1 mx/24 -all", "192.0.2.99", "s@dualmx.example", "pass"},
		{"invalid a/33 permerror", "v=spf1 a/33 -all", "192.0.2.10", "s@dual.example", "permerror"},
		{"invalid a//129 permerror", "v=spf1 a//129 -all", "2001:db8::1", "s@dual.example", "permerror"},
		{"overflow a/99999999999999999999999999 permerror", "v=spf1 a/99999999999999999999999999 -all", "192.0.2.10", "s@dual.example", "permerror"},
		{"overflow a//99999999999999999999999999 permerror", "v=spf1 a//99999999999999999999999999 -all", "2001:db8::1", "s@dual.example", "permerror"},
		{"overflow ip4 permerror", "v=spf1 ip4:192.0.2.1/99999999999999999999999999 -all", "192.0.2.1", "s@dual.example", "permerror"},
		{"overflow ip6 permerror", "v=spf1 ip6:2001:db8::1/99999999999999999999999999 -all", "2001:db8::1", "s@dual.example", "permerror"},
		{"leading zero a/024 permerror", "v=spf1 a/024 -all", "192.0.2.10", "s@dual.example", "permerror"},
		{"leading zero a//064 permerror", "v=spf1 a//064 -all", "2001:db8::1", "s@dual.example", "permerror"},
		{"valid zero a/0//0 passes", "v=spf1 a/0//0 -all", "198.51.100.1", "s@dual.example", "pass"},
		{"valid exact a/32//128 passes", "v=spf1 a/32//128 -all", "192.0.2.10", "s@dual.example", "pass"},
		{"exists with cidr permerror", "v=spf1 exists:dual.example/24 -all", "192.0.2.10", "s@dual.example", "permerror"},
		{"exists without domain permerror", "v=spf1 exists -all", "192.0.2.10", "s@dual.example", "permerror"},
		{"exists with domain passes like a", "v=spf1 exists:dual.example -all", "192.0.2.10", "s@dual.example", "pass"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := verifySPF(context.Background(), lookFor(tc.record, v4AndV6, mxMap), tc.peer, tc.from, "helo.example")
			if got != tc.want {
				t.Fatalf("record %q peer %s from %s: spf=%s, want %s", tc.record, tc.peer, tc.from, got, tc.want)
			}
		})
	}
}

func TestMXSlowEnrichmentStillStores(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	project := createProject(t, st, "mx-slow-enrich")
	createDomain(t, pool, st, project.ID, "in.example", true)

	// DNS blocks until the enrichment context is cancelled (with a
	// fallback so a regression cannot hang the suite forever).
	slowTXT := func(ctx context.Context, _ string) ([]string, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Second):
			return nil, &net.DNSError{IsNotFound: true}
		}
	}
	addr := startTestServer(t, st, Options{
		VerifyAuth:    true,
		EnrichTimeout: 100 * time.Millisecond,
		LookupTXT:     slowTXT,
	})
	client := smtpClient(t, addr)
	raw := rawMessage()
	start := time.Now()
	if err := sendRaw(t, client, "sender@example.net", []string{"anyone@in.example"}, raw); err != nil {
		t.Fatalf("send with slow enrichment: %v (want stored 250)", err)
	}
	elapsed := time.Since(start)
	_ = client.Quit()
	if elapsed > 3*time.Second {
		t.Fatalf("slow enrichment took %s; storage was blocked by enrichment", elapsed)
	}

	messages, _, err := st.ListInbound(context.Background(), project.ID, store.InboundFilter{Limit: 10})
	if err != nil || len(messages) != 1 {
		t.Fatalf("list: %v (%d messages), want the message stored", err, len(messages))
	}
	stored, err := st.GetInboundRaw(context.Background(), project.ID, messages[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stored), "Authentication-Results:") || !strings.HasSuffix(string(stored), string(raw)) {
		t.Fatalf("stored raw missing enrichment header or original suffix:\n%s", stored)
	}
}

func TestRspamdCleanSpamAndFailOpen(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	newBackend := func(srv *httptest.Server, timeout time.Duration) *backend {
		return &backend{log: log, rspamdURL: srv.URL, rspamdTimeout: timeout, rspamdClient: srv.Client()}
	}
	respond := func(body string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, body)
		}))
	}

	// Clean: low score, no action.
	srv := respond(`{"score":1.0,"required_score":15.0,"action":"no action"}`)
	v := newBackend(srv, time.Second).rspamdCheck(context.Background(), "192.0.2.10", []byte("raw"), "sender@example.com", []string{"a@in.example"})
	srv.Close()
	if v.Spam {
		t.Fatalf("clean verdict marked spam: %+v", v)
	}
	if !strings.HasPrefix(v.headerValue(), "clean ") {
		t.Fatalf("header %q, want clean", v.headerValue())
	}

	// Spam by action even with a low score.
	srv = respond(`{"score":1.0,"required_score":15.0,"action":"reject"}`)
	v = newBackend(srv, time.Second).rspamdCheck(context.Background(), "192.0.2.10", []byte("raw"), "sender@example.com", []string{"a@in.example"})
	srv.Close()
	if !v.Spam {
		t.Fatalf("reject action not spam: %+v", v)
	}

	// Spam by score >= required_score.
	srv = respond(`{"score":20.0,"required_score":15.0,"action":"add header"}`)
	v = newBackend(srv, time.Second).rspamdCheck(context.Background(), "192.0.2.10", []byte("raw"), "sender@example.com", []string{"a@in.example"})
	srv.Close()
	if !v.Spam {
		t.Fatalf("score over required not spam: %+v", v)
	}

	// Skipped checks are clean even above the threshold.
	srv = respond(`{"score":99.0,"required_score":15.0,"action":"reject","is_skipped":true}`)
	v = newBackend(srv, time.Second).rspamdCheck(context.Background(), "192.0.2.10", []byte("raw"), "sender@example.com", []string{"a@in.example"})
	srv.Close()
	if v.Spam {
		t.Fatalf("skipped verdict marked spam: %+v", v)
	}

	// 5xx fails open (clean).
	srv500 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	v = newBackend(srv500, time.Second).rspamdCheck(context.Background(), "192.0.2.10", []byte("raw"), "sender@example.com", []string{"a@in.example"})
	srv500.Close()
	if v.Spam {
		t.Fatalf("5xx must fail open clean: %+v", v)
	}

	// Timeout fails open (clean) and returns promptly.
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(300 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, `{"score":99,"required_score":1,"action":"reject"}`)
	}))
	start := time.Now()
	v = newBackend(slow, 30*time.Millisecond).rspamdCheck(context.Background(), "192.0.2.10", []byte("raw"), "sender@example.com", []string{"a@in.example"})
	elapsed := time.Since(start)
	slow.Close()
	if v.Spam {
		t.Fatalf("timeout must fail open clean: %+v", v)
	}
	if elapsed > 250*time.Millisecond {
		t.Fatalf("timeout verdict took %s, want prompt fail-open", elapsed)
	}

	// Headers carry IP/From/Rcpt/Password and the raw body.
	var gotIP, gotFrom, gotRcpt, gotPassword, gotBody string
	capture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotIP, gotFrom, gotRcpt, gotPassword = r.Header.Get("IP"), r.Header.Get("From"), r.Header.Get("Rcpt"), r.Header.Get("Password")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		_, _ = io.WriteString(w, `{"score":0,"required_score":15,"action":"no action"}`)
	}))
	b := newBackend(capture, time.Second)
	b.rspamdPassword = "test-password"
	b.rspamdCheck(context.Background(), "192.0.2.10", []byte("rawmessage"), "sender@example.com", []string{"a@in.example"})
	capture.Close()
	if gotIP != "192.0.2.10" || gotFrom != "sender@example.com" || gotRcpt != "a@in.example" || gotPassword != "test-password" || gotBody != "rawmessage" {
		t.Fatalf("headers ip=%q from=%q rcpt=%q password=%q body=%q", gotIP, gotFrom, gotRcpt, gotPassword, gotBody)
	}
}

func TestMXVerifyAuthAndRspamdPrependHeadersOnlyWhenEnabled(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	project := createProject(t, st, "mx-auth")
	createDomain(t, pool, st, project.ID, "in.example", true)

	rspamd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"score":0.5,"required_score":15,"action":"no action"}`)
	}))
	defer rspamd.Close()

	// The test client is on loopback (127.0.0.1); the record authorizes it
	// so every result in the prepended header is a real evaluation.
	look := fakeDNS{txt: map[string][]string{
		"example.net":        {"v=spf1 ip4:127.0.0.1 -all"},
		"_dmarc.example.net": {"v=DMARC1; p=none;"},
	}}.lookup()

	addr := startTestServer(t, st, Options{
		VerifyAuth:       true,
		LookupTXT:        look.txt,
		LookupIP:         look.ip,
		LookupMX:         look.mx,
		RspamdURL:        rspamd.URL,
		RspamdHTTPClient: rspamd.Client(),
	})
	client := smtpClient(t, addr)
	raw := rawMessage() // From sender@example.net
	if err := sendRaw(t, client, "sender@example.net", []string{"anyone@in.example"}, raw); err != nil {
		t.Fatalf("send: %v", err)
	}
	_ = client.Quit()

	messages, _, err := st.ListInbound(context.Background(), project.ID, store.InboundFilter{Limit: 10})
	if err != nil || len(messages) != 1 {
		t.Fatalf("list: %v (%d messages)", err, len(messages))
	}
	stored, err := st.GetInboundRaw(context.Background(), project.ID, messages[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	text := string(stored)
	for _, want := range []string{"Authentication-Results: mx.test; spf=pass;", "dkim=none;", "dmarc=pass", "X-Herald-Rspamd: clean"} {
		if !strings.Contains(text, want) {
			t.Fatalf("stored raw missing %q:\n%s", want, text)
		}
	}
	if !strings.HasSuffix(text, string(raw)) {
		t.Fatal("original raw is not the suffix of the enriched stored copy")
	}
}
