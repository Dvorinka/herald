package dmarc

import (
	"errors"
	"net"
	"testing"
)

func TestParsePolicy(t *testing.T) {
	rec, err := Parse("v=DMARC1; p=quarantine; sp=reject; pct=50; aspf=s; adkim=r; rua=mailto:a@example.com,mailto:b@example.com; ri=3600")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Policy != "quarantine" || rec.SubdomainPolicy != "reject" || rec.Percent != 50 {
		t.Fatalf("record = %+v", rec)
	}
	if rec.SPFAlignment != AlignmentStrict || rec.DKIMAlignment != AlignmentRelaxed {
		t.Fatalf("alignment = %v/%v", rec.SPFAlignment, rec.DKIMAlignment)
	}
	if len(rec.ReportURI) != 2 || rec.ReportingInterval.Seconds() != 3600 {
		t.Fatalf("reporting = %+v", rec)
	}
	if _, err := Parse("v=DMARC1; p=bogus"); err == nil {
		t.Fatal("expected invalid policy error")
	}
	if _, err := Parse("v=SPF1 mx"); err == nil {
		t.Fatal("expected version error")
	}
}

func TestLookupAndFallbackBehavior(t *testing.T) {
	lookup := func(txt map[string][]string, errs map[string]error) *LookupOptions {
		return &LookupOptions{LookupTXT: func(domain string) ([]string, error) {
			if err := errs[domain]; err != nil {
				return nil, err
			}
			return txt[domain], nil
		}}
	}
	rec, err := LookupWithOptions("example.com", lookup(map[string][]string{
		"_dmarc.example.com": {"v=DMARC1; p=none; aspf=s;"},
	}, nil))
	if err != nil || rec.Policy != "none" || rec.SPFAlignment != AlignmentStrict {
		t.Fatalf("lookup: rec=%+v err=%v", rec, err)
	}
	_, err = LookupWithOptions("missing.example", lookup(nil, map[string]error{
		"_dmarc.missing.example": &net.DNSError{IsNotFound: true},
	}))
	if !errors.Is(err, ErrNoPolicy) {
		t.Fatalf("not found err = %v", err)
	}
	_, err = LookupWithOptions("temp.example", lookup(nil, map[string]error{
		"_dmarc.temp.example": &net.DNSError{IsTemporary: true},
	}))
	if err == nil || errors.Is(err, ErrNoPolicy) {
		t.Fatalf("temporary err = %v", err)
	}
	// Junk prefix record is ignored; malformed records are skipped.
	rec, err = LookupWithOptions("junk.example", lookup(map[string][]string{
		"_dmarc.junk.example": {"v=DMARC1x; p=reject", "v=DMARC1; p=none;"},
	}, nil))
	if err != nil || rec == nil || rec.Policy != "none" {
		t.Fatalf("junk prefix: rec=%+v err=%v", rec, err)
	}
	_, err = LookupWithOptions("bad.example", lookup(map[string][]string{
		"_dmarc.bad.example": {"v=DMARC1; p=not-a-policy", "v=DMARC1; p=none;"},
	}, nil))
	if err != nil {
		t.Fatalf("malformed record should be skipped: %v", err)
	}
}
