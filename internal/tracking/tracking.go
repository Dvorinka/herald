// Package tracking holds the small helpers shared by the email outbox, the
// SMS worker and the push worker: where tracked links point, which URLs are
// skipped, how plain-text URLs are rewritten, and the opt-in token key.
package tracking

import (
	"strings"

	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

// Base is the URL prefix for tracked links and the pixel: the project's
// verified custom tracking domain when present, else the instance public
// URL. Empty means there is nowhere to track.
func Base(ts store.TrackingSettings, publicURL string) string {
	if ts.Domain != nil && *ts.Domain != "" && ts.Status == "verified" {
		return "https://" + *ts.Domain
	}
	return strings.TrimRight(publicURL, "/")
}

// SkipURL reports links that must never be wrapped: herald's own
// consent/tracking endpoints and URLs already wrapped.
func SkipURL(raw, base, publicBase string) bool {
	for _, prefix := range []string{"/t/", "/unsubscribe/", "/preferences/"} {
		if publicBase != "" && strings.HasPrefix(raw, publicBase+prefix) {
			return true
		}
		if base != "" && strings.HasPrefix(raw, base+prefix) {
			return true
		}
	}
	return false
}

// RewriteTextURLs wraps http(s) URLs in a plain-text body. It scans for the
// scheme rather than using a regexp so it can stop at whitespace and drop
// trailing sentence punctuation, matching what mail clients linkify.
func RewriteTextURLs(text string, rewrite func(string) string) string {
	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); {
		if HasSchemeAt(text, i) {
			end := i
			for end < len(text) {
				c := text[end]
				if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '<' || c == '>' || c == '"' || c == '\'' {
					break
				}
				end++
			}
			rawEnd := end
			for rawEnd > i && strings.ContainsRune(".,;:!?)", rune(text[rawEnd-1])) {
				rawEnd--
			}
			raw := text[i:rawEnd]
			if next := rewrite(raw); next != raw {
				b.WriteString(next)
			} else {
				b.WriteString(raw)
			}
			b.WriteString(text[rawEnd:end])
			i = end
			continue
		}
		b.WriteByte(text[i])
		i++
	}
	return b.String()
}

func HasSchemeAt(s string, i int) bool {
	const http, https = "http://", "https://"
	rest := s[i:]
	if len(rest) >= len(http) && strings.EqualFold(rest[:len(http)], http) {
		return true
	}
	return len(rest) >= len(https) && strings.EqualFold(rest[:len(https)], https)
}

// SigningKey derives the optintoken subkey from the worker's secret source.
func SigningKey(keyring *secret.Keyring, key secret.Key) secret.Key {
	if keyring != nil {
		return keyring.DeriveSubkey("optintoken")
	}
	return secret.DeriveSubkey(key, "optintoken")
}
