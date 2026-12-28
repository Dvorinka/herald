package provider

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/store"
)

func TestListUnsubscribePassthrough(t *testing.T) {
	cases := []struct {
		name, value string
		ok          bool
	}{
		{"https", "<https://example.com/unsubscribe?id=1>", true},
		{"mailto", "<mailto:unsubscribe@example.com>", true},
		{"list", "<mailto:leave@example.com>, <https://example.com/leave?x=1>", true},
		{"bare url", "https://example.com/unsubscribe", false},
		{"empty", "", false},
		{"no scheme", "<example.com/unsubscribe>", false},
		{"space inside", "<https://example.com/a b>", false},
		{"trailing comma", "<https://example.com/x>,", false},
	}
	for _, tc := range cases {
		if got := ValidCustomHeader("List-Unsubscribe", tc.value); got != tc.ok {
			t.Errorf("%s: ValidCustomHeader = %v, want %v", tc.name, got, tc.ok)
		}
		// Name matching is case-insensitive.
		if got := ValidCustomHeader("list-unsubscribe", tc.value); got != tc.ok {
			t.Errorf("%s lowercase: = %v, want %v", tc.name, got, tc.ok)
		}
	}
	if !ValidCustomHeader("List-Unsubscribe-Post", "List-Unsubscribe=One") {
		t.Error("legacy one-click value rejected")
	}
	if !ValidCustomHeader("List-Unsubscribe-Post", "List-Unsubscribe=One-Click") {
		t.Error("RFC 8058 one-click value rejected")
	}
	if ValidCustomHeader("List-Unsubscribe-Post", "List-Unsubscribe=Two") {
		t.Error("invalid List-Unsubscribe-Post accepted")
	}

	text := "Hello"
	e := store.Email{
		ID: "em_1", Sender: "sender@example.com", Subject: "Hi", Text: &text,
		Headers: map[string]string{
			"List-Unsubscribe":      "<https://example.com/unsubscribe?id=1>",
			"List-Unsubscribe-Post": "List-Unsubscribe=One",
		},
	}
	raw, err := BuildMIME(e, []string{"customer@example.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"List-Unsubscribe: <https://example.com/unsubscribe?id=1>\r\n",
		"List-Unsubscribe-Post: List-Unsubscribe=One\r\n",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("MIME missing %q:\n%s", want, raw)
		}
	}
	// A malformed value must never reach the wire.
	e.Headers["List-Unsubscribe"] = "https://example.com/unsubscribe"
	if _, err := BuildMIME(e, []string{"customer@example.com"}, nil); err == nil {
		t.Error("BuildMIME accepted malformed List-Unsubscribe")
	}
	// Reply-To is also a header field: a newline must never reach the wire.
	badReply := "reply@example.com\r\nBcc: victim@example.com"
	e.Headers = map[string]string{}
	e.ReplyTo = &badReply
	if _, err := BuildMIME(e, []string{"customer@example.com"}, nil); err == nil {
		t.Error("BuildMIME accepted a Reply-To header containing a newline")
	}
}

// legacyB64Lines is the pre-streaming wrapping, kept in the test to prove
// the streaming writer is byte-identical.
func legacyB64Lines(s string) string {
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

func TestBuildMIMEUTF8AttachmentFilename(t *testing.T) {
	text := "Hello"
	e := store.Email{
		ID: "em_utf8", Sender: "sender@example.com", Subject: "Faktura", Text: &text,
		Attachments: []store.Attachment{{Filename: "Faktura č. 2026-42.pdf", ContentType: "application/pdf", Content: []byte("%PDF")}},
	}
	raw, err := BuildMIME(e, []string{"customer@example.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := string(raw)
	for _, want := range []string{
		"Content-Type: application/pdf; name*=utf-8''Faktura%20%C4%8D.%202026-42.pdf",
		"Content-Disposition: attachment; filename*=utf-8''Faktura%20%C4%8D.%202026-42.pdf",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("MIME missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Faktura č.") {
		t.Errorf("raw non-ASCII filename leaked into MIME headers:\n%s", out)
	}
}

func TestBuildMIMEHonorsStoredMessageID(t *testing.T) {
	text := "Hello"
	custom := "<inv-2026-0042-ab12cd@example.org>"
	raw, err := BuildMIME(store.Email{ID: "em_1", MessageID: custom, Sender: "sender@example.com", Subject: "Hi", Text: &text}, []string{"customer@example.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "Message-ID: "+custom+"\r\n") {
		t.Fatalf("custom Message-ID missing:\n%s", raw)
	}
}

func TestWriteBase64ByteIdenticalWrapping(t *testing.T) {
	for _, n := range []int{0, 1, 2, 3, 56, 57, 58, 59, 114, 115, 1000} {
		data := make([]byte, n)
		for i := range data {
			data[i] = byte(i * 31 % 251)
		}
		var buf bytes.Buffer
		writeBase64(&buf, data)
		want := legacyB64Lines(base64.StdEncoding.EncodeToString(data))
		if buf.String() != want {
			t.Fatalf("n=%d streaming=%q, want legacy %q", n, buf.String(), want)
		}
		for _, line := range strings.Split(strings.TrimSuffix(buf.String(), "\r\n"), "\r\n") {
			if len(line) > 76 {
				t.Fatalf("n=%d line length %d > 76", n, len(line))
			}
		}
	}
}

func TestBuildMIMEStreamingBodyAndAttachmentRoundTrip(t *testing.T) {
	text := strings.Repeat("streaming body line with some bytes ", 40)
	att := make([]byte, 500)
	for i := range att {
		att[i] = byte(i % 256)
	}
	e := store.Email{
		ID: "em_stream", Sender: "sender@example.com", Subject: "Stream",
		Text:        &text,
		Attachments: []store.Attachment{{Filename: "blob.bin", ContentType: "application/octet-stream", Content: att}},
	}
	raw, err := BuildMIME(e, []string{"customer@example.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := string(raw)
	// Body section: exact legacy wrapping present.
	if want := legacyB64Lines(base64.StdEncoding.EncodeToString([]byte(text))); !strings.Contains(out, want) {
		t.Fatal("streamed body section differs from legacy wrapping")
	}
	// Attachment section: exact legacy wrapping present and decodes back.
	if want := legacyB64Lines(base64.StdEncoding.EncodeToString(att)); !strings.Contains(out, want) {
		t.Fatal("streamed attachment section differs from legacy wrapping")
	}
	joined := strings.ReplaceAll(strings.TrimSuffix(legacyB64Lines(base64.StdEncoding.EncodeToString(att)), "\r\n"), "\r\n", "")
	decoded, err := base64.StdEncoding.DecodeString(joined)
	if err != nil || string(decoded) != string(att) {
		t.Fatalf("attachment round trip err=%v equal=%v", err, string(decoded) == string(att))
	}
}
