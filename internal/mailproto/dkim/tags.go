package dkim

import "strings"

func stripWSP(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', '\r', '\n':
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func splitTagParts(s string) []string {
	var parts []string
	start := 0
	inQuote := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inQuote && c == '\\' {
			escaped = true
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if c == ';' && !inQuote {
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	parts = append(parts, s[start:])
	return parts
}

func parseTagList(s string) map[string]string {
	tags := map[string]string{}
	for _, part := range splitTagParts(s) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		if k == "" {
			continue
		}
		tags[k] = strings.TrimSpace(v)
	}
	return tags
}

func isTagWSP(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

// removeBTagValue removes the value of the b= tag (including surrounding
// whitespace) from a DKIM-Signature field value, preserving everything else.
func removeBTagValue(value string) string {
	parts := splitTagParts(value)
	for i, part := range parts {
		j := 0
		for j < len(part) && isTagWSP(part[j]) {
			j++
		}
		nameStart := j
		for j < len(part) && part[j] != '=' && !isTagWSP(part[j]) {
			j++
		}
		name := strings.TrimSpace(part[nameStart:j])
		for j < len(part) && isTagWSP(part[j]) {
			j++
		}
		if j < len(part) && part[j] == '=' {
			j++
		}
		if strings.EqualFold(name, "b") {
			parts[i] = part[:j]
		}
	}
	return strings.Join(parts, ";")
}

func parseHeaderList(s string) []string {
	var out []string
	for _, name := range strings.Split(s, ":") {
		name = strings.ToLower(strings.TrimSpace(name))
		name = strings.Join(strings.Fields(name), "")
		if name != "" {
			out = append(out, name)
		}
	}
	return out
}
