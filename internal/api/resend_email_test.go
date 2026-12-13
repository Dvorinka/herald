package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestResendEmailCopiesStoredEmail(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	rec := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "Billing <billing@example.com>", "to": []string{"jordan@example.com"},
		"cc": []string{"cc@example.com"}, "bcc": []string{"bcc@example.com"},
		"subject": "Again", "text": "body text", "html": "<p>body</p>",
		"reply_to": "replies@example.com",
		"headers":  map[string]string{"X-Custom": "yes"},
		"tags":     map[string]string{"kind": "invoice"},
		"attachments": []map[string]any{{
			"filename": "note.txt", "content_type": "text/plain", "content": "aGVsbG8=", // "hello"
		}},
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send: %d %s", rec.Code, rec.Body)
	}
	srcID := sendResponseID(t, rec.Body.Bytes())

	rec = jsonRequest(t, r, "POST", "/v1/emails/"+srcID+"/resend", key, nil, map[string]string{"Idempotency-Key": "resend-1"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("resend: %d %s", rec.Code, rec.Body)
	}
	newID := sendResponseID(t, rec.Body.Bytes())
	if newID == srcID {
		t.Fatalf("resend returned the source id %q", newID)
	}
	// Idempotency-Key replay returns the same copy.
	rec = jsonRequest(t, r, "POST", "/v1/emails/"+srcID+"/resend", key, nil, map[string]string{"Idempotency-Key": "resend-1"})
	if rec.Code != http.StatusOK || sendResponseID(t, rec.Body.Bytes()) != newID {
		t.Fatalf("resend replay: %d %s", rec.Code, rec.Body)
	}

	rec = jsonRequest(t, r, "GET", "/v1/emails/"+newID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get copy: %d %s", rec.Code, rec.Body)
	}
	var detail struct {
		From       string                         `json:"from"`
		To         []string                       `json:"to"`
		CC         []string                       `json:"cc"`
		BCC        []string                       `json:"bcc"`
		Subject    string                         `json:"subject"`
		Text       *string                        `json:"text"`
		HTML       *string                        `json:"html"`
		ReplyTo    *string                        `json:"reply_to"`
		Headers    []struct{ Name, Value string } `json:"headers"`
		Tags       map[string]string              `json:"tags"`
		Recipients []struct {
			Kind, Address string
		} `json:"recipients"`
		Attachments []struct {
			Filename string `json:"filename"`
			Index    int    `json:"index"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	hasCustom := len(detail.Headers) == 1 && detail.Headers[0].Name == "X-Custom" && detail.Headers[0].Value == "yes"
	if detail.From != "Billing <billing@example.com>" || detail.Subject != "Again" ||
		detail.Text == nil || *detail.Text != "body text" || detail.HTML == nil || *detail.HTML != "<p>body</p>" ||
		detail.ReplyTo == nil || *detail.ReplyTo != "replies@example.com" ||
		!hasCustom || detail.Tags["kind"] != "invoice" {
		t.Fatalf("copy detail mismatch: %+v", detail)
	}
	kinds := map[string][]string{}
	for _, rc := range detail.Recipients {
		kinds[rc.Kind] = append(kinds[rc.Kind], rc.Address)
	}
	if len(kinds["to"]) != 1 || kinds["to"][0] != "jordan@example.com" ||
		len(kinds["cc"]) != 1 || kinds["cc"][0] != "cc@example.com" ||
		len(kinds["bcc"]) != 1 || kinds["bcc"][0] != "bcc@example.com" {
		t.Fatalf("copy recipients = %+v, want the to/cc/bcc split", detail.Recipients)
	}
	if len(detail.Attachments) != 1 || detail.Attachments[0].Filename != "note.txt" {
		t.Fatalf("copy attachments = %+v", detail.Attachments)
	}
	rec = jsonRequest(t, r, "GET", "/v1/emails/"+newID+"/attachments/0", key, nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "hello" {
		t.Fatalf("copy attachment bytes: %d %q", rec.Code, rec.Body.String())
	}
}

func TestResendEmailSweptAndMissing(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	id := sendListedEmail(t, r, key, "jordan@example.com", "Now", nil)

	// Sweep the bodies the way retention does.
	if _, err := d.DB.Exec(context.Background(), `UPDATE emails SET html = NULL, text = NULL WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	rec := jsonRequest(t, r, "POST", "/v1/emails/"+id+"/resend", key, nil, nil)
	if rec.Code != http.StatusConflict || !contains(rec.Body.String(), "email_body_swept") {
		t.Fatalf("swept resend: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/emails/em_missing/resend", key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing resend: %d %s", rec.Code, rec.Body)
	}
}
