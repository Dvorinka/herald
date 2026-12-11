package provider

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"mime"
	netmail "net/mail"
	"sort"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/store"
)

var controlledHeaders = map[string]bool{
	"from": true, "to": true, "cc": true, "bcc": true, "subject": true, "date": true,
	"message-id": true, "reply-to": true, "mime-version": true, "content-type": true,
	"content-transfer-encoding": true, "dkim-signature": true,
}

func cleanHeader(v string) bool { return !strings.ContainsAny(v, "\r\n") }

func validHeaderName(v string) bool {
	if v == "" {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 33 || v[i] == ':' || v[i] > 126 {
			return false
		}
	}
	return true
}

// ValidCustomHeader reports whether a caller-supplied header can be added
// without replacing herald's controlled fields or corrupting the message.
// List-Unsubscribe (RFC 2369) and List-Unsubscribe-Post (RFC 8058) pass
// through verbatim when well-formed; herald never generates or rewrites them.
func ValidCustomHeader(name, value string) bool {
	if !validHeaderName(name) || !cleanHeader(value) || controlledHeaders[strings.ToLower(name)] {
		return false
	}
	switch strings.ToLower(name) {
	case "list-unsubscribe":
		return validListUnsubscribe(value)
	case "list-unsubscribe-post":
		return value == "List-Unsubscribe=One"
	}
	return true
}

func validListUnsubscribe(v string) bool {
	if strings.TrimSpace(v) == "" {
		return false
	}
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if len(part) < 3 || part[0] != '<' || part[len(part)-1] != '>' {
			return false
		}
		uri := part[1 : len(part)-1]
		// An absolute URI: scheme ":" hier-part, no whitespace or brackets.
		colon := strings.Index(uri, ":")
		if colon < 1 || strings.ContainsAny(uri, " \t<>") {
			return false
		}
		for i, c := range uri[:colon] {
			isAlpha := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
			if !isAlpha && !(i > 0 && (c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.')) {
				return false
			}
		}
	}
	return true
}

func encodeHeader(v string) string {
	if strings.IndexFunc(v, func(r rune) bool { return r > 127 }) >= 0 {
		return mime.QEncoding.Encode("utf-8", v)
	}
	return v
}

func b64lines(s string) string {
	var b strings.Builder
	for len(s) > 76 {
		b.WriteString(s[:76])
		b.WriteString("\r\n")
		s = s[76:]
	}
	b.WriteString(s)
	b.WriteString("\r\n")
	return b.String()
}

func writePart(buf *bytes.Buffer, contentType, body string) {
	fmt.Fprintf(buf, "Content-Type: %s; charset=utf-8\r\n", contentType)
	buf.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
	buf.WriteString(b64lines(base64.StdEncoding.EncodeToString([]byte(body))))
}

// BuildMIME makes the exact RFC 822 message handed to the provider. Bcc is an
// envelope recipient and intentionally never appears in the headers.
func BuildMIME(e store.Email, to, cc []string) ([]byte, error) {
	for _, v := range append([]string{e.Sender, e.Subject}, to...) {
		if !cleanHeader(v) {
			return nil, fmt.Errorf("header contains a newline")
		}
	}
	for k, v := range e.Headers {
		if !ValidCustomHeader(k, v) {
			return nil, fmt.Errorf("custom header %q is not allowed", k)
		}
	}
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "From: %s\r\n", encodeHeader(e.Sender))
	fmt.Fprintf(&buf, "To: %s\r\n", encodeHeader(strings.Join(to, ", ")))
	if len(cc) > 0 {
		fmt.Fprintf(&buf, "Cc: %s\r\n", encodeHeader(strings.Join(cc, ", ")))
	}
	fmt.Fprintf(&buf, "Subject: %s\r\n", encodeHeader(e.Subject))
	fmt.Fprintf(&buf, "Date: %s\r\n", time.Now().UTC().Format(time.RFC1123Z))
	messageDomain := "herald.local"
	if a, err := netmail.ParseAddress(e.Sender); err == nil {
		if at := strings.LastIndex(a.Address, "@"); at >= 0 && at+1 < len(a.Address) {
			messageDomain = strings.ToLower(a.Address[at+1:])
		}
	}
	fmt.Fprintf(&buf, "Message-ID: <%s@%s>\r\n", e.ID, messageDomain)
	if e.ReplyTo != nil && *e.ReplyTo != "" {
		fmt.Fprintf(&buf, "Reply-To: %s\r\n", encodeHeader(*e.ReplyTo))
	}
	headerKeys := make([]string, 0, len(e.Headers))
	for k := range e.Headers {
		headerKeys = append(headerKeys, k)
	}
	sort.Strings(headerKeys)
	for _, k := range headerKeys {
		fmt.Fprintf(&buf, "%s: %s\r\n", k, encodeHeader(e.Headers[k]))
	}
	buf.WriteString("MIME-Version: 1.0\r\n")

	html, text := "", ""
	if e.HTML != nil {
		html = *e.HTML
	}
	if e.Text != nil {
		text = *e.Text
	}
	writeBody := func() {
		if html != "" && text != "" {
			boundary := "herald-alt-" + e.ID
			fmt.Fprintf(&buf, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", boundary)
			fmt.Fprintf(&buf, "--%s\r\n", boundary)
			writePart(&buf, "text/plain", text)
			fmt.Fprintf(&buf, "--%s\r\n", boundary)
			writePart(&buf, "text/html", html)
			fmt.Fprintf(&buf, "--%s--\r\n", boundary)
		} else {
			contentType, body := "text/plain", text
			if html != "" {
				contentType, body = "text/html", html
			}
			fmt.Fprintf(&buf, "Content-Type: %s; charset=utf-8\r\n", contentType)
			buf.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
			buf.WriteString(b64lines(base64.StdEncoding.EncodeToString([]byte(body))))
		}
	}
	if len(e.Attachments) == 0 {
		writeBody()
	} else {
		mixed := "herald-mixed-" + e.ID
		fmt.Fprintf(&buf, "Content-Type: multipart/mixed; boundary=%q\r\n\r\n", mixed)
		fmt.Fprintf(&buf, "--%s\r\n", mixed)
		writeBody()
		for _, a := range e.Attachments {
			if !cleanHeader(a.Filename) || !cleanHeader(a.ContentType) {
				return nil, fmt.Errorf("attachment header contains a newline")
			}
			ct := a.ContentType
			if ct == "" {
				ct = "application/octet-stream"
			}
			fmt.Fprintf(&buf, "--%s\r\n", mixed)
			fmt.Fprintf(&buf, "Content-Type: %s; name=%q\r\n", ct, a.Filename)
			buf.WriteString("Content-Transfer-Encoding: base64\r\n")
			fmt.Fprintf(&buf, "Content-Disposition: attachment; filename=%q\r\n\r\n", a.Filename)
			buf.WriteString(b64lines(base64.StdEncoding.EncodeToString(a.Content)))
		}
		fmt.Fprintf(&buf, "--%s--\r\n", mixed)
	}
	return buf.Bytes(), nil
}
