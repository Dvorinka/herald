package authres

import "testing"

func TestParseAndFormat(t *testing.T) {
	in := `mx.example.net; spf=pass smtp.mailfrom=example.com; dkim=fail header.d=example.com; dmarc=softfail header.from=example.com`
	h, err := Parse(in)
	if err != nil {
		t.Fatal(err)
	}
	if h.AuthServID != "mx.example.net" {
		t.Fatalf("authserv-id = %q", h.AuthServID)
	}
	if len(h.Results) != 3 {
		t.Fatalf("results = %+v", h.Results)
	}
	if h.Results[0].Method != "spf" || h.Results[0].Result != "pass" {
		t.Fatalf("spf = %+v", h.Results[0])
	}
	if len(h.Results[0].Properties) != 1 || h.Results[0].Properties[0].Name != "smtp.mailfrom" ||
		h.Results[0].Properties[0].Value != "example.com" {
		t.Fatalf("spf props = %+v", h.Results[0].Properties)
	}
	if h.Results[2].Method != "dmarc" || h.Results[2].Result != "softfail" {
		t.Fatalf("dmarc = %+v", h.Results[2])
	}

	got := Format("mx.example.net",
		Result{Method: "spf", Result: "pass"},
		Result{Method: "dkim", Result: "none"},
		Result{Method: "dmarc", Result: "pass"},
	)
	if got != "mx.example.net; spf=pass; dkim=none; dmarc=pass" {
		t.Fatalf("formatted = %q", got)
	}
}

func TestParseFoldedCommentsAndQuotes(t *testing.T) {
	in := "mx.example.com (gateway) 1;\r\n dkim/1=pass (good) header.d=example.com header.s=sel reason=\"valid signature\";\r\n none"
	h, err := Parse(in)
	if err != nil {
		t.Fatal(err)
	}
	if h.AuthServID != "mx.example.com" || h.Version != "1" {
		t.Fatalf("header = %+v", h)
	}
	if len(h.Results) != 1 {
		t.Fatalf("results = %+v", h.Results)
	}
	r := h.Results[0]
	if r.Method != "dkim" || r.Result != "pass" {
		t.Fatalf("result = %+v", r)
	}
	if len(r.Properties) != 3 || r.Properties[2].Name != "reason" || r.Properties[2].Value != "valid signature" {
		t.Fatalf("props = %+v", r.Properties)
	}
}

func TestParseNoneAndMalformed(t *testing.T) {
	h, err := Parse("mx.example; none")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Results) != 0 {
		t.Fatalf("none results = %+v", h.Results)
	}
	// A malformed trailing segment must not discard earlier verdicts.
	h, err = Parse("mx.example; spf=pass; dkim=fail (unterminated")
	if err != nil {
		t.Fatalf("tolerant parse: %v", err)
	}
	if len(h.Results) != 1 || h.Results[0].Method != "spf" || h.Results[0].Result != "pass" {
		t.Fatalf("partial results = %+v", h.Results)
	}
	// Missing authserv-id is tolerated by treating the first segment as a result.
	h, err = Parse("spf=pass; dkim=fail")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Results) != 2 || h.Results[0].Method != "spf" || h.Results[1].Method != "dkim" {
		t.Fatalf("no authserv results = %+v", h.Results)
	}
	if _, err := Parse(""); err == nil {
		t.Fatal("expected empty error")
	}
}

func TestFoldedQuotedValueHasNoSpuriousSpace(t *testing.T) {
	h, err := Parse("mx.example; dkim=pass reason=\"valid\r\n signature\"")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Results) != 1 || len(h.Results[0].Properties) != 1 {
		t.Fatalf("results = %+v", h.Results)
	}
	if got := h.Results[0].Properties[0].Value; got != "valid signature" {
		t.Fatalf("folded reason = %q", got)
	}
}
