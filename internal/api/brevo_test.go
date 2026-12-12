package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func createBrevoProvider(t *testing.T, r http.Handler, key string, extra map[string]any) providerResponse {
	t.Helper()
	body := map[string]any{"name": "brevo main", "type": "brevo", "api_key": "xkeysib-secret"}
	for k, v := range extra {
		body[k] = v
	}
	rec := jsonRequest(t, r, "POST", "/v1/providers", key, body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create brevo provider: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "xkeysib-secret") {
		t.Fatalf("create response exposes api key: %s", rec.Body)
	}
	var out providerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Type != "brevo" || !out.CredentialsSet {
		t.Fatalf("created brevo provider: %+v", out)
	}
	return out
}

func postBrevoWebhook(t *testing.T, r http.Handler, providerID, payload string, basicUser, basicPass string, useBasic bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/v1/providers/brevo/webhook/"+providerID, strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	if useBasic {
		req.SetBasicAuth(basicUser, basicPass)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestBrevoProviderValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{"name": "bv", "type": "brevo"}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "api_key") {
		t.Fatalf("brevo without api_key: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "bv", "type": "brevo", "api_key": "k", "webhook_username": "herald",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("brevo with half webhook pair: %d %s", rec.Code, rec.Body)
	}
	created := createBrevoProvider(t, r, key, map[string]any{
		"webhook_username": "herald", "webhook_password": "wh-pass",
	})
	rec = jsonRequest(t, r, "GET", "/v1/providers/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "xkeysib-secret") || strings.Contains(rec.Body.String(), "wh-pass") {
		t.Fatalf("get brevo provider leaks credentials: %d %s", rec.Code, rec.Body)
	}
}

func TestBrevoWebhookBounceSuppressesWithBasicAuth(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	provider := createBrevoProvider(t, r, key, map[string]any{
		"webhook_username": "herald", "webhook_password": "wh-pass",
	})
	id := sentEmailID(t, d, key, "gone@example.com")
	markSent(t, d, id)
	payload := func() string {
		raw, _ := json.Marshal(map[string]any{
			"event": "hard_bounce", "email": "gone@example.com",
			"message-id": "<bv-bounce-1@brevo.com>", "tags": []string{id}, "reason": "550 5.1.1 user unknown",
		})
		return string(raw)
	}

	if rec := postBrevoWebhook(t, r, provider.ID, payload(), "", "", false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no basic auth: %d %s", rec.Code, rec.Body)
	}
	if rec := postBrevoWebhook(t, r, provider.ID, payload(), "herald", "wrong", true); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong basic auth: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "sent" {
		t.Fatalf("status after rejected webhooks = %q, want sent", got)
	}

	rec := postBrevoWebhook(t, r, provider.ID, payload(), "herald", "wh-pass", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("bounce webhook: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "bounced" {
		t.Fatalf("status = %q, want bounced", got)
	}
	if n := suppressionCount(t, d, "gone@example.com"); n != 1 {
		t.Fatalf("suppressions = %d, want 1", n)
	}

	rec = postBrevoWebhook(t, r, provider.ID, payload(), "herald", "wh-pass", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("duplicate bounce webhook: %d %s", rec.Code, rec.Body)
	}
	var bounceEvents int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE type = 'email.bounced' AND subject_id = $1`, id).Scan(&bounceEvents); err != nil {
		t.Fatal(err)
	}
	if bounceEvents != 1 || suppressionCount(t, d, "gone@example.com") != 1 {
		t.Fatalf("duplicate applied: events=%d suppressions=%d, want 1/1", bounceEvents, suppressionCount(t, d, "gone@example.com"))
	}
}

func TestBrevoWebhookDeliveryByMessageIDAndUnknown(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	provider := createBrevoProvider(t, r, key, nil)
	id := sentEmailID(t, d, key, "reader@example.com")
	markSent(t, d, id)
	if _, err := d.DB.Exec(context.Background(), `UPDATE emails SET provider = 'brevo', provider_message_id = '<bv-1@brevo.com>' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{
		"event": "delivered", "email": "reader@example.com", "message-id": "<bv-1@brevo.com>",
	})
	rec := postBrevoWebhook(t, r, provider.ID, string(raw), "", "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("delivery webhook: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "delivered" {
		t.Fatalf("status = %q, want delivered", got)
	}

	raw, _ = json.Marshal(map[string]any{
		"event": "hard_bounce", "email": "x@example.com", "message-id": "<unknown@brevo.com>", "tags": []string{"em_doesnotexist000000000000"},
	})
	if rec := postBrevoWebhook(t, r, provider.ID, string(raw), "", "", false); rec.Code != http.StatusOK {
		t.Fatalf("unknown email webhook: %d %s", rec.Code, rec.Body)
	}
	if rec := postBrevoWebhook(t, r, "pv_doesnotexist", string(raw), "", "", false); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown provider webhook: %d %s", rec.Code, rec.Body)
	}
	if rec := postBrevoWebhook(t, r, provider.ID, "{not json", "", "", false); rec.Code != http.StatusBadRequest {
		t.Fatalf("garbage webhook: %d %s", rec.Code, rec.Body)
	}
}
