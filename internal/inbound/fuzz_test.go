package inbound

import (
	"bytes"
	"testing"
)

func strEq(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func addSeeds(f *testing.F) {
	f.Add([]byte("From: a@example.com\r\nTo: b@example.com\r\nSubject: hi\r\nMessage-ID: <m1@example.com>\r\n\r\nbody\r\n"))
	f.Add([]byte(""))
	f.Add([]byte("\x00\xff\xfe garbage \r\n\r\n"))
	f.Add([]byte("From: a@example.com\n\n"))
	f.Add([]byte("Subject: =?utf-8?B?aGVsbG8=?=\r\n\r\n"))
}

func FuzzParse(f *testing.F) {
	addSeeds(f)
	f.Fuzz(func(t *testing.T, raw []byte) {
		p := Parse(raw)
		// Parsing must be total and stable: parsing twice agrees.
		p2 := Parse(raw)
		if len(p.Headers) != len(p2.Headers) || len(p.To) != len(p2.To) {
			t.Fatalf("Parse not deterministic for %q", raw)
		}
		if !strEq(p.Subject, p2.Subject) {
			t.Fatalf("Parse subject not deterministic")
		}
	})
}

func FuzzDedupeHash(f *testing.F) {
	addSeeds(f)
	f.Fuzz(func(t *testing.T, raw []byte) {
		h1 := DedupeHash(raw)
		h2 := DedupeHash(raw)
		if !bytes.Equal(h1, h2) {
			t.Fatalf("DedupeHash not deterministic for %q", raw)
		}
		// Headerless input has no fingerprint.
		if len(raw) == 0 && h1 != nil {
			t.Fatalf("empty input hash = %v, want nil", h1)
		}
	})
}

func FuzzParts(f *testing.F) {
	addSeeds(f)
	f.Fuzz(func(t *testing.T, raw []byte) {
		parts := Parts(raw)
		total := 0
		for _, part := range parts {
			total += len(part.Body)
		}
		if total > len(raw)+1024 {
			t.Fatalf("Parts body total %d exceeds input %d", total, len(raw))
		}
	})
}
