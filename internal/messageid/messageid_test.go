package messageid

import (
	"strings"
	"testing"
)

func TestValid(t *testing.T) {
	valid := []string{
		"<inv-2026-0042-ab12cd@invico.org>",
		"<em_abc123@sender.example>",
		"<a.b+tag@sub.example.test>",
	}
	for _, id := range valid {
		if !Valid(id) {
			t.Errorf("Valid(%q) = false, want true", id)
		}
	}
	invalid := []string{
		"",
		"inv-1@invico.org",
		"<inv-1@invico.org",
		"<inv 1@invico.org>",
		"<inv-1@>",
		"<@invico.org>",
		"<inv-1@invico.org>\r\nBcc: x@y.z",
		"<inv-1@invico.org> extra",
		"<" + strings.Repeat("a", 520) + "@invico.org>",
	}
	for _, id := range invalid {
		if Valid(id) {
			t.Errorf("Valid(%q) = true, want false", id)
		}
	}
}
