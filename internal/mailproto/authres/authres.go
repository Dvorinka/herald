// Package authres parses and formats RFC 8601 Authentication-Results header
// field bodies for herald's inbound auth metadata.
package authres

import (
	"errors"
	"strings"
)

// Property is one method property (for example header.d=example.com).
type Property struct {
	Name  string
	Value string
}

// Result is one method result within an Authentication-Results header.
type Result struct {
	Method     string
	Result     string
	Properties []Property
}

// Header is a parsed Authentication-Results field body.
type Header struct {
	AuthServID string
	Version    string
	Results    []Result
}

// Parse parses an Authentication-Results field body (without the field name).
func Parse(value string) (*Header, error) {
	value = strings.TrimSpace(unfold(value))
	if value == "" {
		return nil, errors.New("authres: empty header")
	}
	h := &Header{}
	segments, splitErr := splitTopLevel(value, ';')
	if len(segments) == 0 {
		if splitErr != nil {
			return nil, splitErr
		}
		return nil, errors.New("authres: empty header")
	}
	first := strings.TrimSpace(segments[0])
	fields, err := tokenize(first)
	if err != nil {
		if len(segments) == 1 {
			return nil, err
		}
		fields = nil
	}
	startResults := 1
	if len(fields) == 0 || strings.Contains(fields[0], "=") {
		// Tolerate headers missing an authserv-id by treating the first
		// segment as a result.
		if len(fields) == 0 && first != "" {
			// fall through and try to parse the first segment as a result below
		}
		h.AuthServID = ""
		startResults = 0
	} else {
		h.AuthServID = fields[0]
		if len(fields) > 1 {
			h.Version = fields[1]
		}
	}
	for _, seg := range segments[startResults:] {
		appendResult(h, seg)
	}
	return h, nil
}

func appendResult(h *Header, seg string) {
	seg = strings.TrimSpace(seg)
	if seg == "" {
		return
	}
	toks, err := tokenize(seg)
	if err != nil || len(toks) == 0 {
		return
	}
	firstTok := toks[0]
	if strings.EqualFold(firstTok, "none") {
		return
	}
	method, result, ok := strings.Cut(firstTok, "=")
	if !ok || method == "" || result == "" {
		return
	}
	method = strings.ToLower(method)
	if slash := strings.IndexByte(method, '/'); slash >= 0 {
		method = method[:slash]
	}
	r := Result{Method: method, Result: strings.ToLower(result)}
	for _, tok := range toks[1:] {
		name, val, ok := strings.Cut(tok, "=")
		if !ok || name == "" {
			continue
		}
		r.Properties = append(r.Properties, Property{Name: name, Value: val})
	}
	h.Results = append(h.Results, r)
}

// ParseHeader is an alias for Parse.
func ParseHeader(value string) (*Header, error) { return Parse(value) }

// Format renders RFC 8601 results as an Authentication-Results field body.
func sanitizeField(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

func Format(authServID string, results ...Result) string {
	authServID = sanitizeField(authServID)
	if authServID == "" {
		authServID = "herald"
	}
	var b strings.Builder
	b.WriteString(authServID)
	for _, r := range results {
		b.WriteString("; ")
		b.WriteString(sanitizeField(r.Method))
		b.WriteByte('=')
		b.WriteString(sanitizeField(r.Result))
		for _, p := range r.Properties {
			b.WriteByte(' ')
			b.WriteString(sanitizeField(p.Name))
			b.WriteByte('=')
			b.WriteString(formatValue(p.Value))
		}
	}
	return b.String()
}

func formatValue(v string) string {
	v = sanitizeField(v)
	if v != "" && isToken(v) {
		return v
	}
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(v); i++ {
		if v[i] == '"' || v[i] == '\\' {
			b.WriteByte('\\')
		}
		b.WriteByte(v[i])
	}
	b.WriteByte('"')
	return b.String()
}

func isToken(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c >= 0x7f || strings.ContainsRune("()<>@,;:\\\"/[]?=", rune(c)) {
			return false
		}
	}
	return true
}

func unfold(v string) string {
	v = strings.ReplaceAll(v, "\r\n", "")
	v = strings.ReplaceAll(v, "\n", "")
	return v
}

// splitTopLevel splits on sep outside quoted strings and nested comments.
func splitTopLevel(s string, sep byte) ([]string, error) {
	var out []string
	start := 0
	depth := 0
	inQuote := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inQuote {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inQuote = false
			}
			continue
		}
		switch c {
		case '"':
			inQuote = true
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		default:
			if c == sep && depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	if inQuote || depth != 0 {
		return out, errors.New("authres: malformed quoting or comment")
	}
	out = append(out, s[start:])
	return out, nil
}

// tokenize splits a segment into whitespace-separated tokens, removing
// comments and unquoting quoted values.
func tokenize(s string) ([]string, error) {
	var out []string
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			break
		}
		if s[i] == '(' {
			end, err := skipComment(s, i)
			if err != nil {
				return nil, err
			}
			i = end
			continue
		}
		var buf strings.Builder
		for i < len(s) && s[i] != ' ' && s[i] != '\t' && s[i] != '(' {
			if s[i] == '"' {
				end, val, err := readQuoted(s, i)
				if err != nil {
					return nil, err
				}
				buf.WriteString(val)
				i = end
				continue
			}
			buf.WriteByte(s[i])
			i++
		}
		if i < len(s) && s[i] == '(' {
			end, err := skipComment(s, i)
			if err != nil {
				return nil, err
			}
			i = end
		}
		if buf.Len() > 0 {
			out = append(out, buf.String())
		}
	}
	return out, nil
}

func skipComment(s string, i int) (int, error) {
	depth := 0
	escaped := false
	for ; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		switch c {
		case '\\':
			escaped = true
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i + 1, nil
			}
		}
	}
	return i, errors.New("authres: unterminated comment")
}

func readQuoted(s string, i int) (int, string, error) {
	var b strings.Builder
	i++ // opening quote
	for i < len(s) {
		c := s[i]
		if c == '\\' && i+1 < len(s) {
			b.WriteByte(s[i+1])
			i += 2
			continue
		}
		if c == '"' {
			return i + 1, b.String(), nil
		}
		b.WriteByte(c)
		i++
	}
	return i, "", errors.New("authres: unterminated quoted string")
}
