package provider

import (
	"bytes"
	"fmt"
	"strings"
)

// rewriteEnvelopeMIME rewrites msg.Raw so its recipient headers come
// strictly from the envelope (msg.To/CC/BCC), not from the raw MIME.
// Providers that deliver the raw message themselves (Gmail API,
// Microsoft Graph MIME upload) derive delivery from those headers, so
// a forwarded or partially-suppressed raw message must not leak its
// stale To/Cc or a now-invalid DKIM-Signature. Non-recipient headers
// and the body are preserved verbatim (folded continuation lines stay
// attached to their header).
func rewriteEnvelopeMIME(msg Message) ([]byte, error) {
	if len(msg.Raw) == 0 {
		return nil, fmt.Errorf("no message body")
	}
	if len(msg.To)+len(msg.CC)+len(msg.BCC) == 0 {
		return nil, fmt.Errorf("no envelope recipients")
	}
	for _, addr := range append(append(append([]string{msg.From}, msg.To...), msg.CC...), msg.BCC...) {
		if strings.ContainsAny(addr, "\r\n") {
			return nil, fmt.Errorf("recipient address %q contains a newline", addr)
		}
	}
	headerBlock, body, ok := splitHeaderBody(msg.Raw)
	if !ok {
		return nil, fmt.Errorf("message has no header/body boundary")
	}

	type logicalHeader struct {
		name  string
		lines []string
	}
	strip := map[string]bool{
		"to": true, "cc": true, "bcc": true,
		"resent-to": true, "resent-cc": true, "resent-bcc": true,
		"dkim-signature": true,
	}
	normalized := strings.ReplaceAll(string(headerBlock), "\r\n", "\n")
	var headers []logicalHeader
	for _, line := range strings.Split(normalized, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && len(headers) > 0 {
			headers[len(headers)-1].lines = append(headers[len(headers)-1].lines, line)
			continue
		}
		name := line
		if i := strings.Index(line, ":"); i >= 0 {
			name = strings.ToLower(strings.TrimSpace(line[:i]))
		} else {
			name = ""
		}
		headers = append(headers, logicalHeader{name: name, lines: []string{line}})
	}

	var out bytes.Buffer
	hasFrom := false
	for _, h := range headers {
		if h.name == "from" {
			hasFrom = true
		}
		if strip[h.name] {
			continue
		}
		for _, l := range h.lines {
			out.WriteString(l)
			out.WriteString("\r\n")
		}
	}
	if !hasFrom && msg.From != "" {
		out.WriteString("From: " + msg.From + "\r\n")
	}
	if len(msg.To) > 0 {
		writeFoldedAddressHeader(&out, "To", msg.To)
	}
	if len(msg.CC) > 0 {
		writeFoldedAddressHeader(&out, "Cc", msg.CC)
	}
	if len(msg.BCC) > 0 {
		writeFoldedAddressHeader(&out, "Bcc", msg.BCC)
	}
	out.WriteString("\r\n")
	out.Write(body)
	return out.Bytes(), nil
}

// writeFoldedAddressHeader writes "Name: a, b, ...\r\n", folding
// between addresses (",\r\n ") so no header line exceeds 78 chars
// (RFC 5322 §2.1.1). A single address longer than the limit cannot be
// folded inside the addr-spec and is written as-is.
func writeFoldedAddressHeader(out *bytes.Buffer, name string, addrs []string) {
	const maxLine = 78
	out.WriteString(name + ": ")
	lineLen := len(name) + 2
	for i, addr := range addrs {
		if i == 0 {
			out.WriteString(addr)
			lineLen += len(addr)
			continue
		}
		// Appending ", addr" costs 2+len(addr). When more addresses
		// follow, reserve one char for the trailing comma a later
		// fold would add, so folded lines stay <= 78 including it.
		limit := maxLine
		if i < len(addrs)-1 {
			limit--
		}
		if lineLen+2+len(addr) > limit {
			out.WriteString(",\r\n ")
			lineLen = 1 + len(addr)
			out.WriteString(addr)
			continue
		}
		out.WriteString(", " + addr)
		lineLen += 2 + len(addr)
	}
	out.WriteString("\r\n")
}

func splitHeaderBody(raw []byte) (headerBlock, body []byte, ok bool) {
	crlf := bytes.Index(raw, []byte("\r\n\r\n"))
	lf := bytes.Index(raw, []byte("\n\n"))
	switch {
	case crlf >= 0 && (lf < 0 || crlf <= lf):
		return raw[:crlf], raw[crlf+4:], true
	case lf >= 0:
		return raw[:lf], raw[lf+2:], true
	default:
		return nil, nil, false
	}
}
