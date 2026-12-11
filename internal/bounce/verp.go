// Package bounce builds and verifies the recipient-bound return paths used
// to authenticate delivery-status reports.
package bounce

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base32"
	"fmt"
	"strings"

	"github.com/Dvorinka/herald/internal/secret"
)

const localPrefix = "bounces+"

var signatureEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// NormalizeDomain validates the operator-configured domain that receives
// DSNs. SMTP envelope domains are ASCII; internationalized domains must be
// configured in their punycode form.
func NormalizeDomain(domain string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(domain))
	if d == "" {
		return "", nil
	}
	if len(d) > 253 || strings.HasSuffix(d, ".") || !strings.Contains(d, ".") {
		return "", fmt.Errorf("bounce domain %q is not a DNS domain", domain)
	}
	for _, label := range strings.Split(d, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", fmt.Errorf("bounce domain %q has an invalid DNS label", domain)
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
				return "", fmt.Errorf("bounce domain %q has a non-ASCII DNS label", domain)
			}
		}
	}
	return d, nil
}

func signature(key secret.Key, projectID, emailID, recipient, domain string) string {
	h := hmac.New(sha256.New, key[:])
	for _, part := range []string{"herald-dsn-verp-v1", projectID, emailID, strings.ToLower(strings.TrimSpace(recipient)), domain} {
		_, _ = h.Write([]byte(part))
		_, _ = h.Write([]byte{0})
	}
	// 96 bits keeps the local part within the RFC 5321 64-octet limit while
	// remaining far beyond practical offline forgery.
	return strings.ToLower(signatureEncoding.EncodeToString(h.Sum(nil)[:12]))
}

// Address returns the recipient-specific envelope sender herald uses for a
// single-recipient handoff. The message-id portion is only informational; the
// trailing MAC is what authenticates the binding.
func Address(key secret.Key, projectID, emailID, recipient, domain string) string {
	return localPrefix + emailID + "." + signature(key, projectID, emailID, recipient, domain) + "@" + domain
}

// Proven reports whether one of the inbound envelope recipients is the exact
// recipient-bound return path for this email, recipient, project and bounce
// domain. Comparison is case-insensitive because MTAs may normalize local
// parts even though SMTP technically treats them as case-sensitive.
func Proven(key secret.Key, projectID, emailID, recipient, domain string, envelopeRecipients []string) bool {
	if domain == "" || recipient == "" {
		return false
	}
	want := Address(key, projectID, emailID, recipient, domain)
	for _, candidate := range envelopeRecipients {
		if strings.EqualFold(strings.TrimSpace(candidate), want) {
			return true
		}
	}
	return false
}
