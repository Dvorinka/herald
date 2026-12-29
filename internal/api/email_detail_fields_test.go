package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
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

func TestGetEmailReturnsSendingAPIKey(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	project, firstKey, firstPlain, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	ensureTestDomain(t, d, project.ID, "example.com")
	batchKey, batchPlain, err := d.Store.CreateAPIKey(ctx, project.ID, "Batch sender", []apikey.Scope{apikey.Send, apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	payload := func(subject string) map[string]any {
		return map[string]any{
			"from": "Billing <billing@example.com>", "to": []string{"to@example.com"},
			"subject": subject, "text": "body",
		}
	}
	getDetail := func(t *testing.T, id string) struct {
		APIKeyID   *string `json:"api_key_id"`
		APIKeyName *string `json:"api_key_name"`
	} {
		t.Helper()
		rec := jsonRequest(t, r, "GET", "/v1/emails/"+id, firstPlain, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("get %s: %d %s", id, rec.Code, rec.Body)
		}
		var out struct {
			APIKeyID   *string `json:"api_key_id"`
			APIKeyName *string `json:"api_key_name"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("get response: %v", err)
		}
		return out
	}

	// Single send records the key behind the request.
	rec := jsonRequest(t, r, "POST", "/v1/emails", firstPlain, payload("Single"), nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("single send: %d %s", rec.Code, rec.Body)
	}
	var sent struct{ ID string }
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil {
		t.Fatalf("send response: %v", err)
	}
	out := getDetail(t, sent.ID)
	if out.APIKeyID == nil || *out.APIKeyID != firstKey.ID {
		t.Errorf("single api_key_id: got %v, want %s", out.APIKeyID, firstKey.ID)
	}
	if out.APIKeyName == nil || *out.APIKeyName != "First key" {
		t.Errorf("single api_key_name: got %v, want First key", out.APIKeyName)
	}

	// Batch send records the batch caller's key, not the reader's.
	rec = jsonRequest(t, r, "POST", "/v1/emails/batch", batchPlain, map[string]any{
		"emails": []map[string]any{payload("Batch")},
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("batch send: %d %s", rec.Code, rec.Body)
	}
	var batch struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &batch); err != nil || len(batch.Data) != 1 {
		t.Fatalf("batch response: %v %s", err, rec.Body)
	}
	out = getDetail(t, batch.Data[0].ID)
	if out.APIKeyID == nil || *out.APIKeyID != batchKey.ID {
		t.Errorf("batch api_key_id: got %v, want %s", out.APIKeyID, batchKey.ID)
	}
	if out.APIKeyName == nil || *out.APIKeyName != "Batch sender" {
		t.Errorf("batch api_key_name: got %v, want Batch sender", out.APIKeyName)
	}

	// Revoked keys are never deleted, so the name still resolves.
	if err := d.Store.RevokeAPIKey(ctx, project.ID, batchKey.ID, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	out = getDetail(t, batch.Data[0].ID)
	if out.APIKeyName == nil || *out.APIKeyName != "Batch sender" {
		t.Errorf("revoked api_key_name: got %v, want Batch sender", out.APIKeyName)
	}

	// A row stored with no key identity (session send, pre-migration row)
	// reports null for both fields.
	legacy, _, err := d.Store.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: project.ID, Sender: "Billing <billing@example.com>", Subject: "Legacy",
		Text: strptr("body"), To: []string{"to@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	out = getDetail(t, legacy.ID)
	if out.APIKeyID != nil || out.APIKeyName != nil {
		t.Errorf("keyless api_key_id/name: got %v/%v, want null/null", out.APIKeyID, out.APIKeyName)
	}
}

func TestGetEmailDerivesBounceFromLatestBounceEvent(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	project, _, plain, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	getBounce := func(t *testing.T, id string) *struct {
		Type       string `json:"type"`
		SMTPCode   string `json:"smtp_code"`
		Diagnostic string `json:"diagnostic"`
		Suppressed bool   `json:"suppressed"`
	} {
		t.Helper()
		rec := jsonRequest(t, r, "GET", "/v1/emails/"+id, plain, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("get %s: %d %s", id, rec.Code, rec.Body)
		}
		var out struct {
			Bounce *struct {
				Type       string `json:"type"`
				SMTPCode   string `json:"smtp_code"`
				Diagnostic string `json:"diagnostic"`
				Suppressed bool   `json:"suppressed"`
			} `json:"bounce"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("get response: %v", err)
		}
		return out.Bounce
	}

	e, _, err := d.Store.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: project.ID, Sender: "Billing <billing@example.com>", Subject: "Bounce",
		Text: strptr("body"), To: []string{"gone@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if b := getBounce(t, e.ID); b != nil {
		t.Fatalf("bounce before feedback: got %+v, want null", *b)
	}

	if _, err := d.Store.RecordDelivery(ctx, e.ID, store.DeliveryInput{
		Kind: "bounced", Class: "hard", Recipient: "gone@example.com",
		Data: map[string]any{"smtp_status": "5.1.1", "diagnostic": "smtp;550 user unknown"},
	}); err != nil {
		t.Fatal(err)
	}
	addr := "gone@example.com"
	if _, err := d.Store.CreateSuppression(ctx, project.ID, "bounce", &addr, nil, "Hard bounce", nil); err != nil {
		t.Fatal(err)
	}
	b := getBounce(t, e.ID)
	if b == nil {
		t.Fatal("bounce after feedback: got null, want hard bounce")
	}
	if b.Type != "hard" || b.SMTPCode != "5.1.1" || b.Diagnostic != "smtp;550 user unknown" || !b.Suppressed {
		t.Errorf("bounce: got %+v, want hard/5.1.1/diagnostic/suppressed", *b)
	}

	// A soft bounce with no suppression reports suppressed=false.
	e2, _, err := d.Store.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: project.ID, Sender: "Billing <billing@example.com>", Subject: "Soft",
		Text: strptr("body"), To: []string{"flaky@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.RecordDelivery(ctx, e2.ID, store.DeliveryInput{
		Kind: "bounced", Class: "soft", Recipient: "flaky@example.com",
		Data: map[string]any{"dsn_status": "4.2.2"},
	}); err != nil {
		t.Fatal(err)
	}
	b = getBounce(t, e2.ID)
	if b == nil || b.Type != "soft" || b.SMTPCode != "4.2.2" || b.Suppressed {
		t.Errorf("soft bounce: got %+v, want soft/4.2.2/not suppressed", b)
	}
}

func strptr(s string) *string { return &s }
