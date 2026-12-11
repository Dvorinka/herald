package bounce

import (
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/secret"
)

func testKey() secret.Key {
	var key secret.Key
	for i := range key {
		key[i] = byte(i + 1)
	}
	return key
}

func TestAddressProvesRecipientBinding(t *testing.T) {
	key := testKey()
	address := Address(key, "pr_test", "em_01JE6X2M8QF3V9T0B2W5K7N4CD", "customer@example.com", "bounces.example.com")
	if !strings.HasPrefix(address, "bounces+em_01JE6X2M8QF3V9T0B2W5K7N4CD.") || !strings.HasSuffix(address, "@bounces.example.com") {
		t.Fatalf("unexpected address shape: %q", address)
	}
	local, _, _ := strings.Cut(address, "@")
	if len(local) > 64 {
		t.Fatalf("local part is %d octets, over the SMTP limit: %q", len(local), local)
	}
	if !Proven(key, "pr_test", "em_01JE6X2M8QF3V9T0B2W5K7N4CD", "customer@example.com", "bounces.example.com", []string{"other@example.com", strings.ToUpper(address)}) {
		t.Fatal("valid recipient-bound address was not proven")
	}
	for _, tc := range []struct {
		name      string
		projectID string
		emailID   string
		recipient string
		domain    string
	}{
		{"project", "pr_other", "em_01JE6X2M8QF3V9T0B2W5K7N4CD", "customer@example.com", "bounces.example.com"},
		{"email", "pr_test", "em_00000000000000000000000000", "customer@example.com", "bounces.example.com"},
		{"recipient", "pr_test", "em_01JE6X2M8QF3V9T0B2W5K7N4CD", "victim@example.com", "bounces.example.com"},
		{"domain", "pr_test", "em_01JE6X2M8QF3V9T0B2W5K7N4CD", "customer@example.com", "other.example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if Proven(key, tc.projectID, tc.emailID, tc.recipient, tc.domain, []string{address}) {
				t.Fatal("recipient-bound address proven for a different binding")
			}
		})
	}
	if Proven(key, "pr_test", "em_01JE6X2M8QF3V9T0B2W5K7N4CD", "customer@example.com", "", []string{address}) {
		t.Fatal("empty bounce domain was accepted")
	}
}

func TestNormalizeDomain(t *testing.T) {
	if got, err := NormalizeDomain(" Bounces.EXAMPLE.com "); err != nil || got != "bounces.example.com" {
		t.Fatalf("valid domain = %q, %v", got, err)
	}
	for _, bad := range []string{"localhost", "example.com.", "-bad.example.com", "bad..example.com", "bad_label.example.com", strings.Repeat("a", 64) + ".example.com"} {
		if _, err := NormalizeDomain(bad); err == nil {
			t.Fatalf("invalid domain %q accepted", bad)
		}
	}
}
