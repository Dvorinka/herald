package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestResendSendCustomMessageID(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	custom := "<inv-2026-0042-ab12cd@mail.invico.org>"

	rec := jsonRequest(t, r, "POST", "/resend/emails", key, map[string]any{
		"from": "Billing <billing@example.com>", "to": "customer@example.com",
		"subject": "Your invoice", "text": "hi",
		"headers": map[string]string{
			"Message-ID":       custom,
			"List-Unsubscribe": "<https://mail.invico.org/unsubscribe/1>",
			"X-Campaign":       "spring",
		},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend send with Message-ID: %d %s", rec.Code, rec.Body)
	}
	id := sendResponseID(t, rec.Body.Bytes())

	rec = jsonRequest(t, r, "GET", "/resend/emails/"+id, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend get: %d %s", rec.Code, rec.Body)
	}
	var resendDetail struct {
		MessageID string `json:"message_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resendDetail); err != nil || resendDetail.MessageID != custom {
		t.Fatalf("resend message_id = %q (err=%v), want %q", resendDetail.MessageID, err, custom)
	}

	rec = jsonRequest(t, r, "GET", "/v1/emails/"+id, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("v1 get: %d %s", rec.Code, rec.Body)
	}
	var v1Detail struct {
		MessageID string `json:"message_id"`
		Headers   []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"headers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v1Detail); err != nil || v1Detail.MessageID != custom {
		t.Fatalf("v1 message_id = %q (err=%v), want %q", v1Detail.MessageID, err, custom)
	}
	seenHeaders := map[string]bool{}
	for _, h := range v1Detail.Headers {
		if strings.EqualFold(h.Name, "Message-ID") {
			t.Fatalf("Message-ID leaked into custom headers: %+v", v1Detail.Headers)
		}
		seenHeaders[h.Name] = true
	}
	if !seenHeaders["List-Unsubscribe"] || !seenHeaders["X-Campaign"] {
		t.Fatalf("custom headers lost: %+v", v1Detail.Headers)
	}

	stored, err := d.Store.EmailByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.MessageID != custom {
		t.Fatalf("stored message_id = %q, want %q", stored.MessageID, custom)
	}
	raw, err := provider.BuildMIME(stored, []string{"customer@example.com"}, nil)
	if err != nil {
		t.Fatalf("BuildMIME: %v", err)
	}
	mime := string(raw)
	if strings.Count(mime, "Message-ID:") != 1 || !strings.Contains(mime, "Message-ID: "+custom+"\r\n") {
		t.Fatalf("built MIME missing single custom Message-ID:\n%s", mime)
	}

	// Header matching is case-insensitive.
	lower := "<inv-2026-0043-lower@mail.invico.org>"
	rec = jsonRequest(t, r, "POST", "/resend/emails", key, map[string]any{
		"from": "billing@example.com", "to": "customer@example.com",
		"subject": "lowercase header", "text": "hi",
		"headers": map[string]string{"message-id": lower},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend send with lowercase message-id: %d %s", rec.Code, rec.Body)
	}
	lowerID := sendResponseID(t, rec.Body.Bytes())
	stored, err = d.Store.EmailByID(context.Background(), lowerID)
	if err != nil || stored.MessageID != lower {
		t.Fatalf("lowercase message_id = %q (err=%v), want %q", stored.MessageID, err, lower)
	}

	// Batch accepts per-item Message-ID headers too.
	batchA := "<inv-batch-a@mail.invico.org>"
	batchB := "<inv-batch-b@mail.invico.org>"
	rec = jsonRequest(t, r, "POST", "/resend/emails/batch", key, []map[string]any{
		{
			"from": "billing@example.com", "to": "a@example.com", "subject": "A", "text": "a",
			"headers": map[string]string{"Message-ID": batchA},
		},
		{
			"from": "billing@example.com", "to": "b@example.com", "subject": "B", "text": "b",
			"headers": map[string]string{"message-id": batchB},
		},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend batch with Message-ID: %d %s", rec.Code, rec.Body)
	}
	var batch struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &batch); err != nil || len(batch.Data) != 2 {
		t.Fatalf("batch response %q (err=%v)", rec.Body, err)
	}
	for i, want := range []string{batchA, batchB} {
		got, err := d.Store.EmailByID(context.Background(), batch.Data[i].ID)
		if err != nil || got.MessageID != want {
			t.Fatalf("batch item %d message_id = %q (err=%v), want %q", i, got.MessageID, err, want)
		}
	}
}

func TestResendCustomMessageIDValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	cases := []struct {
		name    string
		headers map[string]string
		code    string
	}{
		{"missing brackets", map[string]string{"Message-ID": "inv-1@mail.invico.org"}, "invalid_message_id"},
		{"whitespace", map[string]string{"Message-ID": "<inv 1@mail.invico.org>"}, "invalid_message_id"},
		{"newline injection", map[string]string{"Message-ID": "<inv-1@mail.invico.org>\r\nBcc: x@y.z"}, "invalid_message_id"},
		{"trailing token", map[string]string{"Message-ID": "<inv-1@mail.invico.org> extra"}, "invalid_message_id"},
		{"empty", map[string]string{"Message-ID": ""}, "invalid_message_id"},
		{"duplicate casings", map[string]string{"Message-ID": "<a@mail.invico.org>", "message-id": "<a@mail.invico.org>"}, "invalid_header"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := jsonRequest(t, r, "POST", "/resend/emails", key, map[string]any{
				"from": "billing@example.com", "to": "customer@example.com",
				"subject": "bad", "text": "hi", "headers": tc.headers,
			}, nil)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("got %d %s, want 400 %s", rec.Code, rec.Body, tc.code)
			}
			e := resendErr(t, rec.Body.Bytes())
			if e.StatusCode != http.StatusBadRequest || e.Name != tc.code {
				t.Fatalf("error = %+v, want 400 %s", e, tc.code)
			}
		})
	}
	var count int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM emails`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("malformed Message-ID stored %d emails, want 0", count)
	}

	// A malformed item rejects the whole batch before anything is queued.
	rec := jsonRequest(t, r, "POST", "/resend/emails/batch", key, []map[string]any{
		{"from": "billing@example.com", "to": "a@example.com", "subject": "ok", "text": "a"},
		{
			"from": "billing@example.com", "to": "b@example.com", "subject": "bad", "text": "b",
			"headers": map[string]string{"Message-ID": "not-bracketed@mail.invico.org"},
		},
	}, nil)
	if rec.Code != http.StatusBadRequest || resendErr(t, rec.Body.Bytes()).Name != "invalid_message_id" {
		t.Fatalf("batch malformed Message-ID: %d %s", rec.Code, rec.Body)
	}
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM emails`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("rejected batch stored %d emails, want 0", count)
	}
}

func TestResendDuplicateMessageIDConflict(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	mid := "<inv-dup-1@mail.invico.org>"
	payload := map[string]any{
		"from": "billing@example.com", "to": "customer@example.com",
		"subject": "First", "text": "hi",
		"headers": map[string]string{"Message-ID": mid},
	}
	rec := jsonRequest(t, r, "POST", "/resend/emails", key, payload, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("first send: %d %s", rec.Code, rec.Body)
	}
	payload["subject"] = "Duplicate"
	rec = jsonRequest(t, r, "POST", "/resend/emails", key, payload, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate Message-ID: %d %s, want 409", rec.Code, rec.Body)
	}
	if e := resendErr(t, rec.Body.Bytes()); e.StatusCode != http.StatusConflict || e.Name != "message_id_exists" {
		t.Fatalf("duplicate error = %+v, want 409 message_id_exists", e)
	}

	// A batch colliding with an existing project Message-ID is a clean 409,
	// not a unique-constraint 500.
	rec = jsonRequest(t, r, "POST", "/resend/emails/batch", key, []map[string]any{{
		"from": "billing@example.com", "to": "other@example.com",
		"subject": "Batch dup", "text": "hi",
		"headers": map[string]string{"message-id": mid},
	}}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("batch duplicate Message-ID: %d %s, want 409", rec.Code, rec.Body)
	}
	if e := resendErr(t, rec.Body.Bytes()); e.StatusCode != http.StatusConflict || e.Name != "message_id_exists" {
		t.Fatalf("batch duplicate error = %+v, want 409 message_id_exists", e)
	}
	var count int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM emails`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("emails stored = %d, want 1", count)
	}
}

func TestResendCustomMessageIDIdempotency(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	midA := "<inv-idem-a@mail.invico.org>"
	midB := "<inv-idem-b@mail.invico.org>"
	head := map[string]string{"Idempotency-Key": "resend-mid-1"}
	makePayload := func(mid string) map[string]any {
		return map[string]any{
			"from": "billing@example.com", "to": "customer@example.com",
			"subject": "Idempotent", "text": "hi",
			"headers": map[string]string{"Message-ID": mid},
		}
	}
	first := jsonRequest(t, r, "POST", "/resend/emails", key, makePayload(midA), head)
	if first.Code != http.StatusOK {
		t.Fatalf("first send: %d %s", first.Code, first.Body)
	}
	id := sendResponseID(t, first.Body.Bytes())

	replay := jsonRequest(t, r, "POST", "/resend/emails", key, makePayload(midA), head)
	if replay.Code != http.StatusOK || sendResponseID(t, replay.Body.Bytes()) != id {
		t.Fatalf("same payload replay: %d %s", replay.Code, replay.Body)
	}
	lowerKey := map[string]any{
		"from": "billing@example.com", "to": "customer@example.com",
		"subject": "Idempotent", "text": "hi",
		"headers": map[string]string{"message-id": midA},
	}
	lowerReplay := jsonRequest(t, r, "POST", "/resend/emails", key, lowerKey, head)
	if lowerReplay.Code != http.StatusOK || sendResponseID(t, lowerReplay.Body.Bytes()) != id {
		t.Fatalf("lowercase header replay: %d %s", lowerReplay.Code, lowerReplay.Body)
	}

	changed := jsonRequest(t, r, "POST", "/resend/emails", key, makePayload(midB), head)
	if changed.Code != http.StatusConflict {
		t.Fatalf("changed Message-ID with same key: %d %s, want 409", changed.Code, changed.Body)
	}
	if e := resendErr(t, changed.Body.Bytes()); e.StatusCode != http.StatusConflict || e.Name != "idempotency_conflict" {
		t.Fatalf("changed Message-ID error = %+v, want 409 idempotency_conflict", e)
	}
	var count int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM emails`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("emails stored = %d, want 1", count)
	}
}

func TestResendMessageIDDefaultsWhenAbsent(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	rec := jsonRequest(t, r, "POST", "/resend/emails", key, map[string]any{
		"from": "billing@example.com", "to": "customer@example.com",
		"subject": "Default id", "text": "hi",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("send: %d %s", rec.Code, rec.Body)
	}
	id := sendResponseID(t, rec.Body.Bytes())
	want := "<" + id + "@example.com>"
	rec = jsonRequest(t, r, "GET", "/resend/emails/"+id, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	var detail struct {
		MessageID string `json:"message_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil || detail.MessageID != want {
		t.Fatalf("default message_id = %q (err=%v), want %q", detail.MessageID, err, want)
	}
}

func TestV1RejectsMessageIDCustomHeader(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	for _, name := range []string{"Message-ID", "message-id"} {
		rec := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
			"from": "billing@example.com", "to": []string{"customer@example.com"},
			"subject": "Controlled header", "text": "hi",
			"headers": map[string]string{name: "<x@example.org>"},
		}, nil)
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_header" {
			t.Fatalf("%s via /v1 headers: %d %s, want 400 invalid_header", name, rec.Code, rec.Body)
		}
	}
	var count int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM emails`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("rejected /v1 header stored %d emails, want 0", count)
	}
}
