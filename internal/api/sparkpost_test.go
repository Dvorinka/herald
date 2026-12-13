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

func createSparkPostProvider(t *testing.T, r http.Handler, key string, extra map[string]any) providerResponse {
	t.Helper()
	body := map[string]any{"name": "sparkpost main", "type": "sparkpost", "api_key": "sp-api-key"}
	for k, v := range extra {
		body[k] = v
	}
	rec := jsonRequest(t, r, "POST", "/v1/providers", key, body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create sparkpost provider: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "sp-api-key") {
		t.Fatalf("create response exposes api key: %s", rec.Body)
	}
	var out providerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Type != "sparkpost" || !out.CredentialsSet {
		t.Fatalf("created sparkpost provider: %+v", out)
	}
	return out
}

func postSparkPostWebhook(t *testing.T, r http.Handler, providerID, payload string, basicUser, basicPass string, useBasic bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/v1/providers/sparkpost/webhook/"+providerID, strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	if useBasic {
		req.SetBasicAuth(basicUser, basicPass)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestSparkPostProviderValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{"name": "bv", "type": "sparkpost"}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "api_key") {
		t.Fatalf("sparkpost without api_key: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "bv", "type": "sparkpost", "api_key": "k", "webhook_username": "herald",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("sparkpost with half webhook pair: %d %s", rec.Code, rec.Body)
	}
	created := createSparkPostProvider(t, r, key, map[string]any{
		"webhook_username": "herald", "webhook_password": "wh-pass",
	})
	rec = jsonRequest(t, r, "GET", "/v1/providers/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "sp-api-key") || strings.Contains(rec.Body.String(), "wh-pass") {
		t.Fatalf("get sparkpost provider leaks credentials: %d %s", rec.Code, rec.Body)
	}
}

func TestSparkPostWebhookBounceSuppressesWithBasicAuth(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	provider := createSparkPostProvider(t, r, key, map[string]any{
		"webhook_username": "herald", "webhook_password": "wh-pass",
	})
	id := sentEmailID(t, d, key, "gone@example.com")
	markSent(t, d, id)
	payload := func() string {
		raw, _ := json.Marshal([]map[string]any{{
			"type": "bounce", "rcpt_to": "gone@example.com", "transmission_id": "sp-bounce-1",
			"reason": "550 5.1.1 user unknown", "metadata": map[string]any{"herald_email_id": id},
		}})
		return string(raw)
	}

	if rec := postSparkPostWebhook(t, r, provider.ID, payload(), "", "", false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no basic auth: %d %s", rec.Code, rec.Body)
	}
	if rec := postSparkPostWebhook(t, r, provider.ID, payload(), "herald", "wrong", true); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong basic auth: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "sent" {
		t.Fatalf("status after rejected webhooks = %q, want sent", got)
	}

	rec := postSparkPostWebhook(t, r, provider.ID, payload(), "herald", "wh-pass", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("bounce webhook: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "bounced" {
		t.Fatalf("status = %q, want bounced", got)
	}
	if n := suppressionCount(t, d, "gone@example.com"); n != 1 {
		t.Fatalf("suppressions = %d, want 1", n)
	}

	rec = postSparkPostWebhook(t, r, provider.ID, payload(), "herald", "wh-pass", true)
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

func TestSparkPostWebhookDeliveryByMessageIDAndUnknown(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	provider := createSparkPostProvider(t, r, key, nil)
	id := sentEmailID(t, d, key, "reader@example.com")
	markSent(t, d, id)
	if _, err := d.DB.Exec(context.Background(), `UPDATE emails SET provider = 'sparkpost', provider_message_id = 'sp-delivered-1' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal([]map[string]any{{
		"type": "delivery", "rcpt_to": "reader@example.com", "transmission_id": "sp-delivered-1",
	}})
	rec := postSparkPostWebhook(t, r, provider.ID, string(raw), "", "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("delivery webhook: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "delivered" {
		t.Fatalf("status = %q, want delivered", got)
	}

	raw, _ = json.Marshal([]map[string]any{{
		"type": "bounce", "rcpt_to": "x@example.com", "transmission_id": "sp-unknown-1",
		"metadata": map[string]any{"herald_email_id": "em_doesnotexist000000000000"},
	}})
	if rec := postSparkPostWebhook(t, r, provider.ID, string(raw), "", "", false); rec.Code != http.StatusOK {
		t.Fatalf("unknown email webhook: %d %s", rec.Code, rec.Body)
	}
	if rec := postSparkPostWebhook(t, r, "pv_doesnotexist", string(raw), "", "", false); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown provider webhook: %d %s", rec.Code, rec.Body)
	}
	if rec := postSparkPostWebhook(t, r, provider.ID, "{not json", "", "", false); rec.Code != http.StatusBadRequest {
		t.Fatalf("garbage webhook: %d %s", rec.Code, rec.Body)
	}
}
