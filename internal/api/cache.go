package api

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// strongETag returns a quoted strong ETag derived from the representation bytes.
func strongETag(data []byte) string {
	sum := sha256.Sum256(data)
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}

// etagMatches parses an If-None-Match header token-wise (comma-separated
// entity-tags outside quotes, optional W/ weak prefix, or "*") so a value is
// never matched as a substring of a different ETag.
func etagMatches(ifNoneMatch, etag string) bool {
	header := strings.TrimSpace(ifNoneMatch)
	if header == "" {
		return false
	}
	var tokens []string
	start := 0
	inQuote := false
	escaped := false
	for i := 0; i < len(header); i++ {
		switch {
		case escaped:
			escaped = false
		case header[i] == '\\' && inQuote:
			escaped = true
		case header[i] == '"':
			inQuote = !inQuote
		case header[i] == ',' && !inQuote:
			tokens = append(tokens, header[start:i])
			start = i + 1
		}
	}
	tokens = append(tokens, header[start:])
	for _, tok := range tokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		if tok == "*" {
			return true
		}
		tok = strings.TrimPrefix(tok, "W/")
		tok = strings.TrimSpace(tok)
		if tok == etag {
			return true
		}
	}
	return false
}
