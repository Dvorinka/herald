package dkim

import "strings"

// Canonicalization names for header and body canonicalization.
type Canonicalization string

const (
	CanonicalizationSimple  Canonicalization = "simple"
	CanonicalizationRelaxed Canonicalization = "relaxed"
)

type headerField struct {
	rawName  string
	rawValue string
	key      string
}

func newHeaderField(rawName, rawValue string) headerField {
	return headerField{
		rawName:  rawName,
		rawValue: rawValue,
		key:      strings.ToLower(strings.TrimSpace(rawName)),
	}
}

func (f headerField) raw() string { return f.rawName + ":" + f.rawValue }

func isWSP(c byte) bool { return c == ' ' || c == '\t' }

// parseMessage splits a raw RFC 5322 message into header fields and the body.
// Line endings in header fields are normalized to CRLF for canonicalization;
// the body bytes are returned unchanged.
func parseMessage(raw []byte) ([]headerField, []byte, error) {
	pos := 0
	var fields []headerField
	var current *headerField
	for pos < len(raw) {
		start := pos
		nl := -1
		for i := pos; i < len(raw); i++ {
			if raw[i] == '\n' {
				nl = i
				break
			}
		}
		var lineEnd int
		var next int
		if nl < 0 {
			lineEnd = len(raw)
			next = len(raw)
		} else {
			lineEnd = nl
			next = nl + 1
		}
		line := raw[start:lineEnd]
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		if len(line) == 0 {
			bodyStart := next
			if bodyStart > len(raw) {
				bodyStart = len(raw)
			}
			if current != nil {
				fields = append(fields, *current)
				current = nil
			}
			return fields, raw[bodyStart:], nil
		}
		if line[0] == ' ' || line[0] == '\t' {
			if current == nil {
				pos = next
				continue
			}
			current.rawValue += "\r\n" + string(line)
			pos = next
			continue
		}
		if current != nil {
			fields = append(fields, *current)
			current = nil
		}
		colon := -1
		for i, c := range line {
			if c == ':' {
				colon = i
				break
			}
		}
		if colon < 0 {
			pos = next
			continue
		}
		f := newHeaderField(string(line[:colon]), string(line[colon+1:]))
		current = &f
		pos = next
	}
	if current != nil {
		fields = append(fields, *current)
	}
	return fields, nil, nil
}

func validCanonicalization(c Canonicalization) bool {
	return c == CanonicalizationSimple || c == CanonicalizationRelaxed
}

// canonicalizeHeader returns the canonicalized header field including its
// terminating CRLF.
func canonicalizeHeader(f headerField, mode Canonicalization) string {
	if mode == CanonicalizationRelaxed {
		name := strings.ToLower(strings.TrimSpace(f.rawName))
		val := unfoldHeaderValue(f.rawValue)
		val = collapseWSP(val)
		val = strings.Trim(val, " \t")
		return name + ":" + val + "\r\n"
	}
	return f.raw() + "\r\n"
}

func unfoldHeaderValue(v string) string {
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		if v[i] == '\r' && i+2 < len(v) && v[i+1] == '\n' && isWSP(v[i+2]) {
			i++ // drop the CRLF, keep the following WSP
			continue
		}
		if v[i] == '\n' && i+1 < len(v) && isWSP(v[i+1]) {
			continue
		}
		b.WriteByte(v[i])
	}
	return b.String()
}

func collapseWSP(v string) string {
	var b strings.Builder
	inWSP := false
	for i := 0; i < len(v); i++ {
		c := v[i]
		if isWSP(c) {
			if !inWSP {
				b.WriteByte(' ')
				inWSP = true
			}
			continue
		}
		inWSP = false
		b.WriteByte(c)
	}
	return b.String()
}

// canonicalizeBody applies RFC 6376 section 3.4.3/3.4.4 body canonicalization.
func canonicalizeBody(body []byte, mode Canonicalization) []byte {
	lines := strings.Split(string(body), "\r\n")
	if mode == CanonicalizationRelaxed {
		out := make([]string, 0, len(lines))
		for _, line := range lines {
			line = strings.TrimRight(line, " \t")
			var b strings.Builder
			inWSP := false
			for i := 0; i < len(line); i++ {
				c := line[i]
				if isWSP(c) {
					if !inWSP {
						b.WriteByte(' ')
						inWSP = true
					}
					continue
				}
				inWSP = false
				b.WriteByte(c)
			}
			out = append(out, b.String())
		}
		for len(out) > 0 && out[len(out)-1] == "" {
			out = out[:len(out)-1]
		}
		if len(out) == 0 {
			return nil
		}
		return []byte(strings.Join(out, "\r\n") + "\r\n")
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return []byte("\r\n")
	}
	return []byte(strings.Join(lines, "\r\n") + "\r\n")
}
