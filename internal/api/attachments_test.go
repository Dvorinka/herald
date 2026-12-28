package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestSendWithAttachmentsRoundTripAndMIME(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	content := base64.StdEncoding.EncodeToString([]byte("hello file"))
	payload := map[string]any{
		"from": "sender@example.com", "to": []string{"customer@example.com"},
		"subject": "Report", "text": "See attached",
		"attachments": []map[string]any{{"filename": "report.txt", "content_type": "text/plain", "content": content}},
	}
	created := jsonRequest(t, r, "POST", "/v1/emails", key, payload, map[string]string{"Idempotency-Key": "att-1"})
	if created.Code != http.StatusAccepted {
		t.Fatalf("send with attachment: %d %s", created.Code, created.Body)
	}
	id := sendResponseID(t, created.Body.Bytes())

	// Idempotent replay with the same payload returns the same email.
	replay := jsonRequest(t, r, "POST", "/v1/emails", key, payload, map[string]string{"Idempotency-Key": "att-1"})
	if replay.Code != http.StatusOK || sendResponseID(t, replay.Body.Bytes()) != id {
		t.Fatalf("idempotent replay: %d %s", replay.Code, replay.Body)
	}

	detailRec := jsonRequest(t, r, "GET", "/v1/emails/"+id, key, nil, nil)
	var detail struct {
		Attachments []struct {
			Filename    string `json:"filename"`
			ContentType string `json:"content_type"`
			SizeBytes   int64  `json:"size_bytes"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Attachments) != 1 || detail.Attachments[0].Filename != "report.txt" || detail.Attachments[0].SizeBytes != 10 {
		t.Fatalf("attachment metadata: %+v body=%s", detail.Attachments, detailRec.Body)
	}
	if strings.Contains(detailRec.Body.String(), content) {
		t.Fatal("attachment bytes must not be returned in email detail")
	}

	// MIME carries the decoded bytes as a base64 part.
	html := "<p>hi</p>"
	msg, err := provider.BuildMIME(store.Email{ID: id, Sender: "sender@example.com", Subject: "Report", HTML: &html,
		Attachments: []store.Attachment{{Filename: "report.txt", ContentType: "text/plain", Content: []byte("hello file")}}},
		[]string{"customer@example.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := string(msg)
	for _, want := range []string{"multipart/mixed", `filename="report.txt"`, base64.StdEncoding.EncodeToString([]byte("hello file"))} {
		if !strings.Contains(s, want) {
			t.Fatalf("MIME missing %q:\n%s", want, s)
		}
	}
}

func TestSendWithUTF8AttachmentFilename(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	content := base64.StdEncoding.EncodeToString([]byte("hello"))
	payload := map[string]any{
		"from": "sender@example.com", "to": []string{"customer@example.com"},
		"subject": "Faktura", "text": "V příloze",
		"attachments": []map[string]any{{"filename": "Faktura č. 2026-42.pdf", "content_type": "application/pdf", "content": content}},
	}
	created := jsonRequest(t, r, "POST", "/v1/emails", key, payload, nil)
	if created.Code != http.StatusAccepted {
		t.Fatalf("send with UTF-8 attachment: %d %s", created.Code, created.Body)
	}
	id := sendResponseID(t, created.Body.Bytes())
	detailRec := jsonRequest(t, r, "GET", "/v1/emails/"+id, key, nil, nil)
	var detail struct {
		Attachments []struct {
			Filename string `json:"filename"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Attachments) != 1 || detail.Attachments[0].Filename != "Faktura č. 2026-42.pdf" {
		t.Fatalf("attachment filename: %+v", detail.Attachments)
	}
}

func TestSendRejectsBadAttachments(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	base := func(atts any) map[string]any {
		return map[string]any{"from": "sender@example.com", "to": []string{"customer@example.com"},
			"subject": "x", "text": "hi", "attachments": atts}
	}
	cases := []map[string]any{
		base([]map[string]any{{"filename": "../evil.txt", "content": "aGk="}}),
		base([]map[string]any{{"filename": "ok.txt", "content": "not base64!"}}),
		base([]map[string]any{{"filename": "", "content": "aGk="}}),
		base([]map[string]any{{"filename": "ok.txt", "content_type": "not a mime", "content": "aGk="}}),
	}
	for i, payload := range cases {
		rec := jsonRequest(t, r, "POST", "/v1/emails", key, payload, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("case %d: want 400, got %d %s", i, rec.Code, rec.Body)
		}
	}
}
