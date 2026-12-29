// Package domainname normalizes and validates DNS domain names used as
// sending, receiving and tracking identities.
package domainname

import (
	"regexp"
	"strings"

	"golang.org/x/net/idna"
)

var valid = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// Normalize trims whitespace and trailing dots, lowercases, and converts
// internationalized labels to ASCII (punycode). ok is false unless the
// result is a valid DNS domain.
func Normalize(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimRight(s, ".")
	if s == "" {
		return "", false
	}
	ascii, err := idna.Lookup.ToASCII(s)
	if err != nil {
		return "", false
	}
	s = strings.ToLower(strings.TrimRight(ascii, "."))
	if !valid.MatchString(s) {
		return "", false
	}
	return s, true
}
