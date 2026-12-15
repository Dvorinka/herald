package api

import (
	"strings"
	"testing"
)

func TestParseWebhookMapperValidation(t *testing.T) {
	if _, err := parseWebhookMapper(`{"from":"a","to":"b"}`); err != nil {
		t.Fatalf("valid mapping rejected: %v", err)
	}
	if _, err := parseWebhookMapper(`{"raw":"payload"}`); err != nil {
		t.Fatalf("raw mapping rejected: %v", err)
	}
	// ../etc segment: path "../etc" starts with dot -> regex rejects.
	if _, err := parseWebhookMapper(`{"from":"a","to":"../etc"}`); err == nil {
		t.Fatal("dot-dot path accepted")
	}
	if _, err := parseWebhookMapper(`{"from":"a"}`); err == nil {
		t.Fatal("from without to accepted")
	}
	if _, err := parseWebhookMapper(`{"from":"a","to":"b","bogus":1}`); err == nil {
		t.Fatal("unknown field accepted")
	}
	if _, err := parseWebhookMapper(`{"raw":"x","headers":{"Bad Header":"x"}}`); err == nil {
		t.Fatal("bad header name accepted")
	}
	if _, err := parseWebhookMapper(`not json`); err == nil {
		t.Fatal("non-JSON accepted")
	}
}

func TestApplyWebhookMapperFields(t *testing.T) {
	m, err := parseWebhookMapper(`{"from":"sender.email","to":"recipients","cc":"cc_list","subject":"title","text":"body.text","html":"body.html","headers":{"X-Source":"meta.source"}}`)
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{
		"sender":     map[string]any{"email": "Alice <alice@example.com>"},
		"recipients": []any{"bob@example.net", map[string]any{"address": "carol@example.net"}},
		"cc_list":    "dan@example.net",
		"title":      "Hi\nInjected: yes",
		"body":       map[string]any{"text": "plain hello", "html": "<p>html hello</p>"},
		"meta":       map[string]any{"source": "shop\r\nX-Evil: 1"},
	}
	raw, recipients, err := applyWebhookMapper(m, body)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{
		"From: Alice <alice@example.com>\r\n",
		"To: bob@example.net, carol@example.net\r\n",
		"Cc: dan@example.net\r\n",
		"Subject: Hi Injected: yes\r\n", // CRLF stripped, no new header
		"X-Source: shop  X-Evil: 1\r\n",
		"Content-Type: multipart/alternative",
		"Message-ID: <webhook-",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("mapped MIME missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "\nInjected:") {
		t.Fatalf("header injection survived:\n%s", text)
	}
	if len(recipients) != 3 {
		t.Fatalf("recipients = %v, want bob+carol+dan", recipients)
	}
	// Deterministic Message-ID for identical content.
	raw2, _, _ := applyWebhookMapper(m, body)
	id1 := extractMsgID(text)
	id2 := extractMsgID(string(raw2))
	if id1 == "" || id1 != id2 {
		t.Fatalf("message ids differ or empty: %q %q", id1, id2)
	}
}

func extractMsgID(mime string) string {
	for _, line := range strings.Split(mime, "\r\n") {
		if strings.HasPrefix(line, "Message-ID: ") {
			return strings.TrimPrefix(line, "Message-ID: ")
		}
	}
	return ""
}

func TestApplyWebhookMapperRaw(t *testing.T) {
	m, err := parseWebhookMapper(`{"raw":"payload.raw","to":"extra_to"}`)
	if err != nil {
		t.Fatal(err)
	}
	rawMsg := "From: a@example.com\r\nTo: bob@example.net\r\nCc: carol@example.net\r\nSubject: s\r\n\r\nbody\r\n"
	body := map[string]any{
		"payload":  map[string]any{"raw": rawMsg},
		"extra_to": "dan@example.net",
	}
	raw, recipients, err := applyWebhookMapper(m, body)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != rawMsg {
		t.Fatalf("raw passthrough altered bytes:\n%q", raw)
	}
	if len(recipients) != 3 {
		t.Fatalf("recipients = %v, want bob+carol+dan", recipients)
	}
	if _, _, err := applyWebhookMapper(m, map[string]any{}); err == nil {
		t.Fatal("missing raw field accepted")
	}
}

func TestApplyWebhookMapperMissingField(t *testing.T) {
	m, _ := parseWebhookMapper(`{"from":"sender","to":"recipients"}`)
	if _, _, err := applyWebhookMapper(m, map[string]any{"sender": "a@example.com"}); err == nil {
		t.Fatal("missing to field accepted")
	}
	if _, _, err := applyWebhookMapper(m, map[string]any{"recipients": "b@example.net"}); err == nil {
		t.Fatal("missing from field accepted")
	}
}
