package messageid

import (
	"strings"
	"testing"
)

func TestValid(t *testing.T) {
	valid := []string{
		"<inv-2026-0042-ab12cd@example.org>",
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
		"inv-1@example.org",
		"<inv-1@example.org",
		"<inv 1@example.org>",
		"<inv-1@>",
		"<@example.org>",
		"<inv-1@example.org>\r\nBcc: x@y.z",
		"<inv-1@example.org> extra",
		"<a..b@example.org>",
		"<.a@example.org>",
		"<a.@example.org>",
		"<a@example..org>",
		"<" + strings.Repeat("a", 520) + "@example.org>",
	}
	for _, id := range invalid {
		if Valid(id) {
			t.Errorf("Valid(%q) = true, want false", id)
		}
	}
}
