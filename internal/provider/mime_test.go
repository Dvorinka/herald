package provider

import (
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/store"
)

func TestListUnsubscribePassthrough(t *testing.T) {
	cases := []struct {
		name, value string
		ok          bool
	}{
		{"https", "<https://example.com/unsubscribe?id=1>", true},
		{"mailto", "<mailto:unsubscribe@example.com>", true},
		{"list", "<mailto:leave@example.com>, <https://example.com/leave?x=1>", true},
		{"bare url", "https://example.com/unsubscribe", false},
		{"empty", "", false},
		{"no scheme", "<example.com/unsubscribe>", false},
		{"space inside", "<https://example.com/a b>", false},
		{"trailing comma", "<https://example.com/x>,", false},
	}
	for _, tc := range cases {
		if got := ValidCustomHeader("List-Unsubscribe", tc.value); got != tc.ok {
			t.Errorf("%s: ValidCustomHeader = %v, want %v", tc.name, got, tc.ok)
		}
		// Name matching is case-insensitive.
		if got := ValidCustomHeader("list-unsubscribe", tc.value); got != tc.ok {
			t.Errorf("%s lowercase: = %v, want %v", tc.name, got, tc.ok)
		}
	}
	if !ValidCustomHeader("List-Unsubscribe-Post", "List-Unsubscribe=One") {
		t.Error("RFC 8058 one-click value rejected")
	}
	if ValidCustomHeader("List-Unsubscribe-Post", "List-Unsubscribe=Two") {
		t.Error("invalid List-Unsubscribe-Post accepted")
	}

	text := "Hello"
	e := store.Email{
		ID: "em_1", Sender: "sender@example.com", Subject: "Hi", Text: &text,
		Headers: map[string]string{
			"List-Unsubscribe":      "<https://example.com/unsubscribe?id=1>",
			"List-Unsubscribe-Post": "List-Unsubscribe=One",
		},
	}
	raw, err := BuildMIME(e, []string{"customer@example.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"List-Unsubscribe: <https://example.com/unsubscribe?id=1>\r\n",
		"List-Unsubscribe-Post: List-Unsubscribe=One\r\n",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("MIME missing %q:\n%s", want, raw)
		}
	}
	// A malformed value must never reach the wire.
	e.Headers["List-Unsubscribe"] = "https://example.com/unsubscribe"
	if _, err := BuildMIME(e, []string{"customer@example.com"}, nil); err == nil {
		t.Error("BuildMIME accepted malformed List-Unsubscribe")
	}
}
