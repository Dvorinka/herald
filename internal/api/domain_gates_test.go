package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

type domainGateResponse struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Sending   bool   `json:"sending"`
	Receiving bool   `json:"receiving"`
}

func createGateDomain(t *testing.T, r http.Handler, key, name string) domainGateResponse {
	t.Helper()
	rec := jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": name}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create domain %s: %d %s", name, rec.Code, rec.Body)
	}
	var d domainGateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if !d.Sending || !d.Receiving {
		t.Fatalf("new domain flags = sending %v receiving %v, want both true", d.Sending, d.Receiving)
	}
	return d
}

func patchDomain(t *testing.T, r http.Handler, key, id string, body map[string]any) domainGateResponse {
	t.Helper()
	rec := jsonRequest(t, r, "PATCH", "/v1/domains/"+id, key, body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch domain %v: %d %s", body, rec.Code, rec.Body)
	}
	var d domainGateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestDomainSendingGate(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	dom := createGateDomain(t, r, key, "mail.example.com")
	ensureTestDomain(t, d, projectIDBySlug(t, d, "acme"), "mail.example.com")
	dom.Status = "verified"

	// Empty and mistyped patches are refused; omitted-provider patches work.
	rec := jsonRequest(t, r, "PATCH", "/v1/domains/"+dom.ID, key, map[string]any{}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_request") {
		t.Fatalf("empty patch: %d %s, want 400 invalid_request", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/domains/"+dom.ID, key, map[string]any{"sending": "no"}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_request") {
		t.Fatalf("mistyped patch: %d %s, want 400 invalid_request", rec.Code, rec.Body)
	}

	updated := patchDomain(t, r, key, dom.ID, map[string]any{"sending": false})
	if updated.Sending || !updated.Receiving || updated.Status != dom.Status {
		t.Fatalf("after sending=false: %+v, want sending off, receiving on, status unchanged", updated)
	}

	payload := map[string]any{
		"from": "Sender <sender@mail.example.com>", "to": []string{"customer@example.com"},
		"subject": "Gate", "text": "body",
	}
	rec = jsonRequest(t, r, "POST", "/v1/emails", key, payload, nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "domain_sending_disabled") {
		t.Fatalf("live send from disabled domain: %d %s, want 422 domain_sending_disabled", rec.Code, rec.Body)
	}
	var count int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM emails`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("emails stored=%d, want 0 (refused sends create nothing)", count)
	}

	// Test-mode keys are exempt: sandbox records are never delivered.
	testKey := createKeyThroughAPI(t, r, key, map[string]any{
		"name": "sandbox", "scopes": []string{"send"}, "mode": "test",
	})
	rec = jsonRequest(t, r, "POST", "/v1/emails", testKey.Key, payload, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("test send from disabled domain: %d %s, want 202", rec.Code, rec.Body)
	}

	// Re-enabling sending lets live mail queue again.
	updated = patchDomain(t, r, key, dom.ID, map[string]any{"sending": true})
	if !updated.Sending {
		t.Fatalf("after sending=true: %+v", updated)
	}
	rec = jsonRequest(t, r, "POST", "/v1/emails", key, payload, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("live send after re-enable: %d %s, want 202", rec.Code, rec.Body)
	}
}

func TestDomainSendingGateBatch(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	dom := createGateDomain(t, r, key, "mail.example.com")
	ensureTestDomain(t, d, projectIDBySlug(t, d, "acme"), "mail.example.com")
	ensureTestDomain(t, d, projectIDBySlug(t, d, "acme"), "other.example.com")
	patchDomain(t, r, key, dom.ID, map[string]any{"sending": false})

	item := func(from, subject string) map[string]any {
		return map[string]any{"from": from, "to": []string{"customer@example.com"}, "subject": subject, "text": "body"}
	}
	rec := jsonRequest(t, r, "POST", "/v1/emails/batch", key, map[string]any{"emails": []any{
		item("Sender <sender@mail.example.com>", "Gate"),
		item("Sender <sender@other.example.com>", "Owned"),
	}}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("batch: %d %s, want 202", rec.Code, rec.Body)
	}
	var out struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Data) != 2 {
		t.Fatalf("batch results = %d, want 2: %s", len(out.Data), rec.Body)
	}
	errObj, _ := out.Data[0]["error"].(map[string]any)
	if errObj["code"] != "domain_sending_disabled" {
		t.Fatalf("disabled-domain item = %v, want domain_sending_disabled error: %s", out.Data[0], rec.Body)
	}
	if out.Data[1]["id"] == nil || out.Data[1]["error"] != nil {
		t.Fatalf("ungated neighbour = %v, want created id: %s", out.Data[1], rec.Body)
	}
	var count int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM emails`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("emails stored=%d, want 1 (only the ungated neighbour)", count)
	}

	// Test-mode batch items are exempt, like single sends.
	testKey := createKeyThroughAPI(t, r, key, map[string]any{
		"name": "sandbox", "scopes": []string{"send"}, "mode": "test",
	})
	rec = jsonRequest(t, r, "POST", "/v1/emails/batch", testKey.Key, map[string]any{"emails": []any{
		item("Sender <sender@mail.example.com>", "Gate"),
	}}, nil)
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"status":"test"`) {
		t.Fatalf("test-mode batch from disabled domain: %d %s, want 202 test item", rec.Code, rec.Body)
	}
}

func pushGateInbound(t *testing.T, r http.Handler, key, subject, rcptTo string) *httptest.ResponseRecorder {
	t.Helper()
	raw := []byte("From: Sender <sender@example.com>\r\nTo: " + rcptTo + "\r\nSubject: " + subject + "\r\nMessage-ID: <" + subject + "@example.com>\r\n\r\nbody\r\n")
	req := httptest.NewRequest("POST", "/v1/inbound", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "message/rfc822")
	req.Header.Set("X-Herald-Rcpt-To", rcptTo)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestDomainReceivingGate(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	dom := createGateDomain(t, r, key, "mail.example.com")
	updated := patchDomain(t, r, key, dom.ID, map[string]any{"receiving": false})
	if updated.Receiving || !updated.Sending {
		t.Fatalf("after receiving=false: %+v, want receiving off, sending on", updated)
	}

	// Every recipient domain receiving-disabled: refused before storage.
	rec := pushGateInbound(t, r, key, "gate-off", "rcpt@mail.example.com")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "domain_receiving_disabled") {
		t.Fatalf("push to disabled domain: %d %s, want 403 domain_receiving_disabled", rec.Code, rec.Body)
	}
	var count int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM inbound_messages`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("inbound stored=%d, want 0 (refused pushes store nothing)", count)
	}

	// One recipient outside a disabled domain stores the whole message.
	rec = pushGateInbound(t, r, key, "gate-mixed", "rcpt@mail.example.com, other@example.org")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("mixed push: %d %s, want 202", rec.Code, rec.Body)
	}

	// Re-enabling receiving stores normally again.
	patchDomain(t, r, key, dom.ID, map[string]any{"receiving": true})
	rec = pushGateInbound(t, r, key, "gate-back-on", "rcpt@mail.example.com")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("push after re-enable: %d %s, want 202", rec.Code, rec.Body)
	}
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM inbound_messages`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("inbound stored=%d, want 2", count)
	}
}
