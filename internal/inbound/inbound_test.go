package inbound

import "testing"

func TestParseMinimalHeaders(t *testing.T) {
	raw := []byte("From: Sender <sender@example.com>\r\nTo: rcpt@example.com\r\nSubject: Hello\r\nDate: Tue, 09 Dec 2026 10:00:00 +0000\r\nMessage-ID: <m1@example.com>\r\n\r\nbody\r\n")
	p := Parse(raw)
	if p.ParseError != nil || p.From == nil || *p.From != "Sender <sender@example.com>" || p.Subject == nil || *p.Subject != "Hello" {
		t.Fatalf("parsed %+v", p)
	}
	if p.MessageID == nil || *p.MessageID != "<m1@example.com>" || p.HeaderDate == nil {
		t.Fatalf("missing fields %+v", p)
	}
}

func TestParseBadMessageIsStoredFailure(t *testing.T) {
	p := Parse([]byte("bad\x00header"))
	if p.ParseError == nil {
		t.Fatal("expected parse error")
	}
}
