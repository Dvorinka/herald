// Package messageid owns the deterministic RFC 5322 Message-ID herald puts
// on outbound mail and the small parser used to recover references from
// reply headers.
package messageid

import (
	"net/mail"
	"regexp"
	"strings"
)

// New returns the stable id BuildMIME has always derived from the email row:
// the herald id in the sender's domain. Keeping that derivation deterministic
// lets existing outbound rows be backfilled without changing their wire id.
func New(emailID, sender string) string {
	domain := "herald.local"
	if a, err := mail.ParseAddress(sender); err == nil {
		if at := strings.LastIndex(a.Address, "@"); at >= 0 && at+1 < len(a.Address) {
			domain = strings.ToLower(a.Address[at+1:])
		}
	}
	return "<" + emailID + "@" + domain + ">"
}

// messageIDPattern matches one canonical RFC 5322 Message-ID in angle
// brackets: printable ASCII id-left, @, and a DNS-shaped id-right. The
// caller-provided id is written verbatim into the Message-ID header, so
// whitespace, control bytes and malformed brackets are rejected here.
var messageIDPattern = regexp.MustCompile("^<[A-Za-z0-9!#$%&'*+/=?^_`{|}~.-]+@[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?>$")

// Valid reports whether raw is a canonical Message-ID suitable for a
// caller-supplied outbound header.
func Valid(raw string) bool {
	if len(raw) > 512 || !messageIDPattern.MatchString(raw) {
		return false
	}
	inner := raw[1 : len(raw)-1]
	left, right, ok := strings.Cut(inner, "@")
	if !ok || left == "" || right == "" {
		return false
	}
	if strings.HasPrefix(left, ".") || strings.HasSuffix(left, ".") || strings.Contains(left, "..") {
		return false
	}
	if strings.HasPrefix(right, ".") || strings.HasSuffix(right, ".") || strings.Contains(right, "..") {
		return false
	}
	return true
}

var bracketedID = regexp.MustCompile(`<[^<>\s]+>`)

// Extract returns deduplicated bracketed message ids in header order. Angle
// brackets are canonical because that is how both RFC 5322 references and
// herald's stored outbound ids are written. Bare fallback tokens are accepted
// for the small amount of non-compliant mail that omits the brackets.
func Extract(values ...string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		if !strings.HasPrefix(v, "<") {
			v = "<" + strings.Trim(v, "<>") + ">"
		}
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	for _, value := range values {
		matches := bracketedID.FindAllString(value, -1)
		if len(matches) > 0 {
			for _, match := range matches {
				add(match)
			}
			continue
		}
		for _, tok := range strings.FieldsFunc(value, func(r rune) bool {
			return r == ' ' || r == '\t' || r == '\r' || r == '\n' || r == ',' || r == ';'
		}) {
			if strings.Contains(tok, "@") {
				add(tok)
			}
		}
	}
	return out
}
