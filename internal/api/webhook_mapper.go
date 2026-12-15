package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/Dvorinka/herald/internal/inbound"
)

// webhookMapper is the operator-configured field mapping for a
// generic webhook inbound source, stored as JSON in the sealed
// credentials blob (mapper_json). Paths are dotted lookups into
// the request JSON object ("from.address", "recipients.0.email").
type webhookMapper struct {
	Raw       string            `json:"raw,omitempty"`
	From      string            `json:"from,omitempty"`
	To        string            `json:"to,omitempty"`
	Cc        string            `json:"cc,omitempty"`
	Subject   string            `json:"subject,omitempty"`
	Text      string            `json:"text,omitempty"`
	HTML      string            `json:"html,omitempty"`
	MessageID string            `json:"message_id,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
}

var (
	mapperPathRe   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.\-]*$`)
	mapperHeaderRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9\-]*$`)
)

// parseWebhookMapper validates and decodes a mapper config. At
// least a raw passthrough or a from+to pair is required.
func parseWebhookMapper(s string) (webhookMapper, error) {
	var m webhookMapper
	dec := json.NewDecoder(strings.NewReader(s))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, fmt.Errorf("mapper_json is not a valid mapping object: %v", err)
	}
	paths := map[string]string{"raw": m.Raw, "from": m.From, "to": m.To, "cc": m.Cc, "subject": m.Subject, "text": m.Text, "html": m.HTML, "message_id": m.MessageID}
	for name, p := range paths {
		if p != "" && !mapperPathRe.MatchString(p) {
			return m, fmt.Errorf("mapper %s path %q is not a dotted field path", name, p)
		}
	}
	if len(m.Headers) > 20 {
		return m, fmt.Errorf("mapper headers exceed 20 entries")
	}
	for h, p := range m.Headers {
		if !mapperHeaderRe.MatchString(h) {
			return m, fmt.Errorf("mapper header name %q is invalid", h)
		}
		if !mapperPathRe.MatchString(p) {
			return m, fmt.Errorf("mapper header %s path %q is not a dotted field path", h, p)
		}
	}
	if m.Raw == "" && (m.From == "" || m.To == "") {
		return m, fmt.Errorf("mapper needs either raw or both from and to")
	}
	return m, nil
}

// lookupPath walks body by dotted path; numeric segments index
// arrays. The second result is false when any segment is absent.
func lookupPath(body map[string]any, path string) (any, bool) {
	var cur any = body
	for _, seg := range strings.Split(path, ".") {
		switch node := cur.(type) {
		case map[string]any:
			v, ok := node[seg]
			if !ok {
				return nil, false
			}
			cur = v
		case []any:
			var idx int
			if _, err := fmt.Sscanf(seg, "%d", &idx); err != nil || idx < 0 || idx >= len(node) {
				return nil, false
			}
			cur = node[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

func scalarString(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case float64:
		return fmt.Sprintf("%v", t), true
	case bool:
		return fmt.Sprintf("%v", t), true
	default:
		return "", false
	}
}

// addressList renders a mapped to/cc value: a string becomes a
// one-element list; an array contributes its string entries and
// the address/email fields of object entries.
func addressList(v any) ([]string, bool) {
	switch t := v.(type) {
	case string:
		if strings.TrimSpace(t) == "" {
			return nil, false
		}
		return []string{t}, true
	case []any:
		var out []string
		for _, item := range t {
			switch e := item.(type) {
			case string:
				if strings.TrimSpace(e) != "" {
					out = append(out, e)
				}
			case map[string]any:
				for _, k := range []string{"address", "email", "value"} {
					if s, ok := scalarString(e[k]); ok && strings.TrimSpace(s) != "" {
						out = append(out, s)
						break
					}
				}
			}
		}
		return out, len(out) > 0
	}
	return nil, false
}

// stripHeaderCRLF makes a value safe to place in a MIME header.
func stripHeaderCRLF(s string) string {
	r := strings.NewReplacer("\r", " ", "\n", " ")
	return r.Replace(s)
}

// applyWebhookMapper turns a request JSON body into raw MIME plus
// envelope recipients per the mapper. With `raw` set, the mapped
// string is the message verbatim and recipients derive from its
// To/Cc/Delivered-To headers (plus any mapped to/cc fields).
func applyWebhookMapper(m webhookMapper, body map[string]any) ([]byte, []string, error) {
	extra := map[string]string{}
	for h, p := range m.Headers {
		if v, ok := lookupPath(body, p); ok {
			if s, ok := scalarString(v); ok && strings.TrimSpace(s) != "" {
				extra[h] = stripHeaderCRLF(s)
			}
		}
	}
	if m.Raw != "" {
		v, ok := lookupPath(body, m.Raw)
		if !ok {
			return nil, nil, fmt.Errorf("mapper field %q is missing from the request body", m.Raw)
		}
		s, ok := scalarString(v)
		if !ok || strings.TrimSpace(s) == "" {
			return nil, nil, fmt.Errorf("mapper field %q is not a non-empty string", m.Raw)
		}
		raw := []byte(s)
		recipients := deriveRecipients(raw)
		// Explicit to/cc mappings extend (never replace) the
		// header-derived envelope.
		for _, p := range []string{m.To, m.Cc} {
			if p == "" {
				continue
			}
			if v, ok := lookupPath(body, p); ok {
				if list, ok := addressList(v); ok {
					recipients = appendUnique(recipients, list...)
				}
			}
		}
		if len(recipients) == 0 {
			return nil, nil, fmt.Errorf("mapped message has no derivable envelope recipients")
		}
		return raw, recipients, nil
	}

	fromV, ok := lookupPath(body, m.From)
	if !ok {
		return nil, nil, fmt.Errorf("mapper field %q is missing from the request body", m.From)
	}
	from, ok := scalarString(fromV)
	if !ok || strings.TrimSpace(from) == "" {
		return nil, nil, fmt.Errorf("mapper field %q is not a non-empty string", m.From)
	}
	toV, ok := lookupPath(body, m.To)
	if !ok {
		return nil, nil, fmt.Errorf("mapper field %q is missing from the request body", m.To)
	}
	to, ok := addressList(toV)
	if !ok {
		return nil, nil, fmt.Errorf("mapper field %q is not a recipient or list of recipients", m.To)
	}
	var cc []string
	if m.Cc != "" {
		if v, ok := lookupPath(body, m.Cc); ok {
			cc, _ = addressList(v)
		}
	}
	subject := mappedString(body, m.Subject)
	text := mappedString(body, m.Text)
	html := mappedString(body, m.HTML)
	messageID := mappedString(body, m.MessageID)
	if messageID == "" {
		sum := sha256.Sum256([]byte(from + "\x00" + strings.Join(to, ",") + "\x00" + subject + "\x00" + text + "\x00" + html))
		messageID = "<webhook-" + hex.EncodeToString(sum[:8]) + "@herald.local>"
	}
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "From: %s\r\n", stripHeaderCRLF(from))
	fmt.Fprintf(&buf, "To: %s\r\n", stripHeaderCRLF(strings.Join(to, ", ")))
	if len(cc) > 0 {
		fmt.Fprintf(&buf, "Cc: %s\r\n", stripHeaderCRLF(strings.Join(cc, ", ")))
	}
	fmt.Fprintf(&buf, "Subject: %s\r\n", stripHeaderCRLF(subject))
	fmt.Fprintf(&buf, "Message-ID: %s\r\n", stripHeaderCRLF(messageID))
	for h, v := range extra {
		fmt.Fprintf(&buf, "%s: %s\r\n", h, v)
	}
	buf.WriteString("MIME-Version: 1.0\r\n")
	if html != "" && text != "" {
		boundary := "herald-webhook-boundary"
		fmt.Fprintf(&buf, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", boundary)
		fmt.Fprintf(&buf, "--%s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n%s\r\n", boundary, base64.StdEncoding.EncodeToString([]byte(text)))
		fmt.Fprintf(&buf, "--%s\r\nContent-Type: text/html; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n%s\r\n--%s--\r\n", boundary, base64.StdEncoding.EncodeToString([]byte(html)), boundary)
	} else if html != "" {
		buf.WriteString("Content-Type: text/html; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n")
		buf.WriteString(base64.StdEncoding.EncodeToString([]byte(html)))
	} else {
		buf.WriteString("Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n")
		buf.WriteString(base64.StdEncoding.EncodeToString([]byte(text)))
	}
	recipients := appendUnique(nil, to...)
	recipients = appendUnique(recipients, cc...)
	return buf.Bytes(), recipients, nil
}

func mappedString(body map[string]any, path string) string {
	if path == "" {
		return ""
	}
	if v, ok := lookupPath(body, path); ok {
		if s, ok := scalarString(v); ok {
			return s
		}
	}
	return ""
}

func appendUnique(in []string, add ...string) []string {
	seen := map[string]bool{}
	for _, s := range in {
		seen[strings.ToLower(s)] = true
	}
	for _, s := range add {
		k := strings.ToLower(s)
		if !seen[k] {
			seen[k] = true
			in = append(in, s)
		}
	}
	return in
}

// deriveRecipients extracts envelope recipients from a raw
// message's address headers (To/Cc/Delivered-To/X-Original-To),
// for raw-passthrough mappings without explicit to/cc fields.
func deriveRecipients(raw []byte) []string {
	parsed := inbound.Parse(raw)
	var out []string
	add := func(v string) {
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if lt := strings.Index(part, "<"); lt >= 0 {
				if gt := strings.Index(part[lt:], ">"); gt >= 0 {
					part = strings.TrimSpace(part[lt+1 : lt+gt])
				}
			}
			if part != "" {
				out = appendUnique(out, part)
			}
		}
	}
	for _, h := range parsed.Headers {
		switch {
		case strings.EqualFold(h["name"], "To"), strings.EqualFold(h["name"], "Cc"),
			strings.EqualFold(h["name"], "Delivered-To"), strings.EqualFold(h["name"], "X-Original-To"):
			add(h["value"])
		}
	}
	return out
}
