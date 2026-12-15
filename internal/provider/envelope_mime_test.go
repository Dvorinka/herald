package provider

import (
	"strings"
	"testing"
)

func envelopeTestMessage() Message {
	raw := "From: sender@example.com\r\n" +
		"To: stale@example.com\r\n" +
		"Cc: stale-cc@example.com\r\n" +
		"Resent-To: resent@example.com\r\n" +
		"DKIM-Signature: v=1; d=example.com; b=abc\r\n" +
		"\tfolded-dkim\r\n" +
		"Subject: Hi\r\n" +
		"X-Custom: keep\r\n" +
		" folded-value\r\n" +
		"\r\n" +
		"body text\r\n"
	return Message{
		From: "sender@example.com",
		To:   []string{"to@example.com"},
		CC:   []string{"cc@example.com"},
		BCC:  []string{"bcc@example.com"},
		Raw:  []byte(raw),
	}
}

func TestRewriteEnvelopeMIMEStripsAndRewrites(t *testing.T) {
	out, err := rewriteEnvelopeMIME(envelopeTestMessage())
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{
		"From: sender@example.com\r\n",
		"To: to@example.com\r\n",
		"Cc: cc@example.com\r\n",
		"Bcc: bcc@example.com\r\n",
		"Subject: Hi\r\n",
		"X-Custom: keep\r\n folded-value\r\n",
		"\r\nbody text\r\n",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("rewritten MIME missing %q:\n%q", want, s)
		}
	}
	for _, unwanted := range []string{"stale@example.com", "stale-cc@example.com", "resent@example.com", "DKIM-Signature", "folded-dkim"} {
		if strings.Contains(s, unwanted) {
			t.Fatalf("rewritten MIME leaked %q:\n%q", unwanted, s)
		}
	}
	if !strings.HasSuffix(s, "body text\r\n") {
		t.Fatalf("body not verbatim at end: %q", s)
	}
}

func TestRewriteEnvelopeMIMEAddsMissingFrom(t *testing.T) {
	msg := envelopeTestMessage()
	msg.Raw = []byte("Subject: Hi\r\n\r\nbody\r\n")
	msg.From = "bounce@example.com"
	out, err := rewriteEnvelopeMIME(msg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "From: bounce@example.com\r\n") {
		t.Fatalf("missing added From header: %q", out)
	}
}

func TestRewriteEnvelopeMIMELineEndingSplit(t *testing.T) {
	msg := envelopeTestMessage()
	msg.Raw = []byte("From: sender@example.com\nTo: stale@example.com\nSubject: Hi\n\nbody\n")
	out, err := rewriteEnvelopeMIME(msg)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if strings.Contains(s, "stale@example.com") || !strings.Contains(s, "Bcc: bcc@example.com\r\n") || !strings.HasSuffix(s, "body\n") {
		t.Fatalf("LF-split rewrite wrong: %q", s)
	}
}

func TestRewriteEnvelopeMIMERejects(t *testing.T) {
	base := envelopeTestMessage()

	noRaw := base
	noRaw.Raw = nil
	if _, err := rewriteEnvelopeMIME(noRaw); err == nil {
		t.Fatal("empty Raw accepted")
	}

	noRcpt := base
	noRcpt.To, noRcpt.CC, noRcpt.BCC = nil, nil, nil
	if _, err := rewriteEnvelopeMIME(noRcpt); err == nil {
		t.Fatal("empty envelope accepted")
	}

	injectTo := base
	injectTo.To = []string{"victim@example.com\r\nBcc: evil@example.com"}
	if _, err := rewriteEnvelopeMIME(injectTo); err == nil {
		t.Fatal("CRLF injection in To accepted")
	}

	injectFrom := base
	injectFrom.From = "a@example.com\nBcc: evil@example.com"
	if _, err := rewriteEnvelopeMIME(injectFrom); err == nil {
		t.Fatal("CRLF injection in From accepted")
	}

	injectBCC := base
	injectBCC.BCC = []string{"bcc@example.com\r\nX-Evil: 1"}
	if _, err := rewriteEnvelopeMIME(injectBCC); err == nil {
		t.Fatal("CRLF injection in BCC accepted")
	}

	noBoundary := base
	noBoundary.Raw = []byte("From: sender@example.com\r\nSubject: Hi\r\n")
	if _, err := rewriteEnvelopeMIME(noBoundary); err == nil {
		t.Fatal("missing header/body boundary accepted")
	}
}
