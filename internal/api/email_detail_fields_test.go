package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestGetEmailReturnsAttemptsIdempotencyKeyAndSize(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	content := base64.StdEncoding.EncodeToString([]byte("attachment-bytes"))
	rec := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from":    "Billing <billing@example.com>",
		"to":      []string{"to@example.com"},
		"subject": "Fields", "html": "<p>hi</p>", "text": "hi",
		"attachments": []map[string]any{{"filename": "report.txt", "content_type": "text/plain", "content": content}},
	}, map[string]string{"Idempotency-Key": "detail-fields-1"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send: %d %s", rec.Code, rec.Body)
	}
	var sent struct{ ID string }
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil {
		t.Fatalf("send response: %v", err)
	}

	// One worker claim bumps the attempt counter the detail read reports.
	if _, ok, err := d.Store.ClaimEmail(context.Background(), "smtp"); err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}

	rec = jsonRequest(t, r, "GET", "/v1/emails/"+sent.ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Attempts       int     `json:"attempts"`
		IdempotencyKey *string `json:"idempotency_key"`
		SizeBytes      int64   `json:"size_bytes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("get response: %v", err)
	}
	if out.Attempts != 1 {
		t.Errorf("attempts: got %d, want 1", out.Attempts)
	}
	if out.IdempotencyKey == nil || *out.IdempotencyKey != "detail-fields-1" {
		t.Errorf("idempotency_key: got %v, want detail-fields-1", out.IdempotencyKey)
	}
	wantSize := int64(len("<p>hi</p>") + len("hi") + len("attachment-bytes"))
	if out.SizeBytes != wantSize {
		t.Errorf("size_bytes: got %d, want %d", out.SizeBytes, wantSize)
	}

	// A send without the header reports a null key.
	rec = jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "Billing <billing@example.com>", "to": []string{"to@example.com"},
		"subject": "No key", "text": "body",
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send without key: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil {
		t.Fatalf("send response: %v", err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/emails/"+sent.ID, key, nil, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("get response: %v", err)
	}
	if out.IdempotencyKey != nil {
		t.Errorf("idempotency_key without header: got %q, want null", *out.IdempotencyKey)
	}
	if out.Attempts != 0 {
		t.Errorf("attempts before claim: got %d, want 0", out.Attempts)
	}
}
