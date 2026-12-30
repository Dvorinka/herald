package dnscheck

import (
	"net"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/store"
)

func TestCloudflareRecordsUseReturnPathHost(t *testing.T) {
	cf := "cloudflare"
	d := store.Domain{Name: "mail.example.test", Provider: &cf}
	records := Records(d, "smtp")
	if len(records) != 2 {
		t.Fatalf("records=%+v, want SPF and DMARC", records)
	}
	if records[0].Host != "cf-bounce.mail.example.test" || records[0].Value != "v=spf1 include:_spf.mx.cloudflare.net ~all" || !records[0].Required {
		t.Fatalf("SPF record=%+v", records[0])
	}
	if records[1].Host != "_dmarc.mail.example.test" || records[1].Value != "v=DMARC1; p=reject;" || records[1].Required {
		t.Fatalf("DMARC record=%+v", records[1])
	}
}

func TestDefaultRecordsKeepApexSPF(t *testing.T) {
	records := Records(store.Domain{Name: "mail.example.test"}, "smtp")
	if len(records) == 0 || records[0].Host != "mail.example.test" || !strings.HasPrefix(records[0].Value, "v=spf1") {
		t.Fatalf("records=%+v", records)
	}
}

func TestValueMatchesAllowsCombinedSPF(t *testing.T) {
	expected := "v=spf1 include:amazonses.com ~all"
	for _, actual := range []string{
		expected,
		"v=spf1 include:amazonses.com ~all",
		"v=spf1 include:_spf.purelymail.com include:amazonses.com ~all",
		"v=spf1 include:amazonses.com mx -all",
	} {
		if !ValueMatches(expected, actual) {
			t.Errorf("ValueMatches(%q, %q) = false, want true", expected, actual)
		}
	}
	for _, actual := range []string{
		"v=spf1 include:_spf.purelymail.com ~all",
		"v=spf1 ~all",
		"not an spf record",
	} {
		if ValueMatches(expected, actual) {
			t.Errorf("ValueMatches(%q, %q) = true, want false", expected, actual)
		}
	}
	if got := ValueMatches("v=spf1 mx ~all", "v=spf1 mx include:_spf.example.net ~all"); !got {
		t.Error("combined SPF with mx mechanism not accepted")
	}
	if !ValueMatches(expected, "v=spf1 +include:amazonses.com ~all") {
		t.Error("+include qualifier should satisfy include mechanism")
	}
	if ValueMatches(expected, "v=spf1 -include:amazonses.com ~all") {
		t.Error("-include qualifier must not satisfy include mechanism")
	}
}

func TestSESv2SkipsHeraldDKIM(t *testing.T) {
	prov := "sesv2"
	pub := "MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8A"
	d := store.Domain{Name: "mail.example.test", Provider: &prov, DKIMSelector: "h1", DKIMPublicKey: &pub}
	for _, r := range Records(d, "smtp") {
		if strings.Contains(r.Purpose, "DKIM") {
			t.Fatalf("sesv2 must not require Herald DKIM record, got %+v", r)
		}
	}
}

func TestSPFAnswerSet(t *testing.T) {
	const want = "v=spf1 include:amazonses.com ~all"
	for _, values := range [][]string{{want, "V=SPF1 mx -all"}, {"v=spf1 -all include:amazonses.com"}, {"v=spf1 -include:amazonses.com include:amazonses.com"}} {
		if ok, found := MatchValues(want, values); ok || found == "" {
			t.Errorf("accepted or hid invalid policies %q", values)
		}
	}
	if ok, _ := MatchValues(want, []string{"other", want}); !ok {
		t.Error("unrelated TXT rejected")
	}
	if ok, found := MatchValues("v=DMARC1; p=reject", []string{want}); ok || found != "" {
		t.Error("unrelated SPF treated as a DMARC policy")
	}
}

func TestRecordsWithOptionsMXAndReceivingOnly(t *testing.T) {
	ses := "ses"
	inOnly := store.Domain{Name: "in.example.org", Sending: false, Receiving: true, Provider: &ses}
	recs := RecordsWithOptions(inOnly, Options{InstanceProvider: "ses", MXHost: "mx.herald.example."})
	if len(recs) != 1 || recs[0].Type != "MX" || recs[0].Host != "in.example.org" || recs[0].Value != "10 mx.herald.example" || !recs[0].Required {
		t.Fatalf("receiving-only records = %+v", recs)
	}

	both := store.Domain{Name: "example.org", Sending: true, Receiving: true, Provider: &ses}
	bothRecs := RecordsWithOptions(both, Options{InstanceProvider: "ses", MXHost: "MX.Herald.Example."})
	var hasSPF, hasMX bool
	for _, r := range bothRecs {
		if r.Type == "TXT" && strings.HasPrefix(r.Value, "v=spf1") && r.Required {
			hasSPF = true
		}
		if r.Type == "MX" && r.Value == "10 mx.herald.example" && !r.Required {
			hasMX = true
		}
	}
	if !hasSPF || !hasMX {
		t.Fatalf("dual domain records missing required SPF or recommended MX: %+v", bothRecs)
	}

	if NormalizeMXHost("localhost") != "" || NormalizeMXHost("invalid") != "" || NormalizeMXHost(" MX.Example.COM. ") != "mx.example.com" {
		t.Fatal("NormalizeMXHost mismatch")
	}
}

func TestMatchMX(t *testing.T) {
	mxs := []*net.MX{{Pref: 20, Host: "backup.example.net."}, {Pref: 5, Host: "MX.Herald.Example."}}
	if ok, found := MatchMX("10 mx.herald.example", mxs); !ok || found != "" {
		t.Fatalf("expected match, got ok=%v found=%q", ok, found)
	}
	ok, found := MatchMX("10 other.example.net", mxs)
	if ok || found != "5 mx.herald.example, 20 backup.example.net" {
		t.Fatalf("expected sorted mismatch, got ok=%v found=%q", ok, found)
	}
}
