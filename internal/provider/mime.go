package provider

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"sort"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/messageid"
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
		trimmed := strings.TrimSpace(value)
		return trimmed == "List-Unsubscribe=One" || trimmed == "List-Unsubscribe=One-Click"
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

// attachmentMediaHeaders renders the Content-Type and Content-Disposition
// header values for one attachment. ASCII names keep the historical quoted
// form byte-for-byte; UTF-8 names use RFC 2231 encoding so MIME parsers and
// mail clients recover the original name.
func attachmentMediaHeaders(ct, filename string) (string, string, error) {
	if !cleanHeader(ct) || !cleanHeader(filename) {
		return "", "", fmt.Errorf("attachment header contains a newline")
	}
	ascii := true
	for i := 0; i < len(filename); i++ {
		if filename[i] < 32 || filename[i] > 126 {
			ascii = false
			break
		}
	}
	if ascii {
		return fmt.Sprintf("%s; name=%q", ct, filename), fmt.Sprintf("attachment; filename=%q", filename), nil
	}
	mediaType, params, err := mime.ParseMediaType(ct)
	if err != nil {
		return "", "", fmt.Errorf("attachment content type is invalid: %w", err)
	}
	params["name"] = filename
	ctHeader := mime.FormatMediaType(mediaType, params)
	dispHeader := mime.FormatMediaType("attachment", map[string]string{"filename": filename})
	if ctHeader == "" || dispHeader == "" {
		return "", "", fmt.Errorf("attachment filename cannot be encoded")
	}
	return ctHeader, dispHeader, nil
}

// base64LineWriter wraps base64 output at 76 chars with CRLF (RFC 2045)
// as a streaming io.Writer, so callers never materialize the whole encoded
// body or attachment. Finish emits the trailing CRLF, matching the
// historical b64lines output byte for byte (including the empty body,
// which encodes to a single CRLF).
type base64LineWriter struct {
	w    io.Writer
	line []byte
	// flushed records a full 76-char line already terminated with CRLF,
	// so Finish does not add a second one at an exact boundary.
	flushed bool
}

func (b *base64LineWriter) Write(p []byte) (int, error) {
	total := len(p)
	for len(p) > 0 {
		room := 76 - len(b.line)
		if room > len(p) {
			room = len(p)
		}
		b.line = append(b.line, p[:room]...)
		p = p[room:]
		if len(b.line) == 76 {
			if _, err := b.w.Write(b.line); err != nil {
				return 0, err
			}
			if _, err := io.WriteString(b.w, "\r\n"); err != nil {
				return 0, err
			}
			b.line = b.line[:0]
			b.flushed = true
		}
	}
	return total, nil
}

func (b *base64LineWriter) Finish() error {
	if len(b.line) == 0 && b.flushed {
		return nil
	}
	if len(b.line) > 0 {
		if _, err := b.w.Write(b.line); err != nil {
			return err
		}
		b.line = nil
	}
	_, err := io.WriteString(b.w, "\r\n")
	return err
}

// writeBase64 streams data base64-encoded with 76-char CRLF wrapping
// directly into buf.
func writeBase64(buf *bytes.Buffer, data []byte) {
	wrapped := &base64LineWriter{w: buf}
	enc := base64.NewEncoder(base64.StdEncoding, wrapped)
	_, _ = enc.Write(data)
	_ = enc.Close()
	_ = wrapped.Finish()
}

func writePart(buf *bytes.Buffer, contentType, body string) {
	fmt.Fprintf(buf, "Content-Type: %s; charset=utf-8\r\n", contentType)
	buf.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
	writeBase64(buf, []byte(body))
}

// BuildMIME makes the exact RFC 822 message handed to the provider. Bcc is an
// envelope recipient and intentionally never appears in the headers.
func BuildMIME(e store.Email, to, cc []string) ([]byte, error) {
	check := make([]string, 0, 2+len(to)+len(cc))
	check = append(check, e.Sender, e.Subject)
	check = append(check, to...)
	check = append(check, cc...)
	for _, v := range check {
		if !cleanHeader(v) {
			return nil, fmt.Errorf("header contains a newline")
		}
	}
	if e.ReplyTo != nil && !cleanHeader(*e.ReplyTo) {
		return nil, fmt.Errorf("reply-to contains a newline")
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
	wireMessageID := e.MessageID
	if wireMessageID == "" {
		wireMessageID = messageid.New(e.ID, e.Sender)
	}
	if !cleanHeader(wireMessageID) {
		return nil, fmt.Errorf("message id contains a newline")
	}
	fmt.Fprintf(&buf, "Message-ID: %s\r\n", wireMessageID)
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
			writeBase64(&buf, []byte(body))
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
			ct := a.ContentType
			if ct == "" {
				ct = "application/octet-stream"
			}
			ctHeader, dispHeader, err := attachmentMediaHeaders(ct, a.Filename)
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(&buf, "--%s\r\n", mixed)
			fmt.Fprintf(&buf, "Content-Type: %s\r\n", ctHeader)
			buf.WriteString("Content-Transfer-Encoding: base64\r\n")
			fmt.Fprintf(&buf, "Content-Disposition: %s\r\n\r\n", dispHeader)
			writeBase64(&buf, a.Content)
		}
		fmt.Fprintf(&buf, "--%s--\r\n", mixed)
	}
	return buf.Bytes(), nil
}
