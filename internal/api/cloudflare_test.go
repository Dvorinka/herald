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

func createCloudflareProvider(t *testing.T, r http.Handler, key string, extra map[string]any) providerResponse {
	t.Helper()
	body := map[string]any{"name": "cloudflare main", "type": "cloudflare", "api_token": "cf-secret-token", "account_id": "acct123"}
	for k, v := range extra {
		body[k] = v
	}
	rec := jsonRequest(t, r, "POST", "/v1/providers", key, body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create cloudflare provider: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "cf-secret-token") {
		t.Fatalf("create response exposes api token: %s", rec.Body)
	}
	var out providerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Type != "cloudflare" || !out.CredentialsSet {
		t.Fatalf("created cloudflare provider: %+v", out)
	}
	return out
}

func postCloudflareWebhook(t *testing.T, r http.Handler, providerID, payload string, basicUser, basicPass string, useBasic bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/v1/providers/cloudflare/webhook/"+providerID, strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	if useBasic {
		req.SetBasicAuth(basicUser, basicPass)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func cloudflareBouncePayload(emailID string) string {
	raw, _ := json.Marshal(map[string]any{
		"type": "cf.email.sending.message.bounced",
		"payload": map[string]any{
			"eventId": "0190d0c4-bounce-1", "messageId": "0101018f-msg-bounced",
			"sender": "noreply@example.com", "recipient": "gone@example.com",
			"delivery": map[string]any{"status": "bounced", "smtpResponse": "550 5.1.1 User unknown"},
			"bounce":   map[string]any{"type": "hard", "classification": "permanent_failure", "reason": "550 5.1.1 User unknown"},
		},
		"metadata": map[string]any{"eventTimestamp": "2026-06-01T02:48:57.132Z"},
	})
	_ = emailID
	return string(raw)
}

func TestCloudflareProviderValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{"name": "cf", "type": "cloudflare", "account_id": "acct123"}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "api_token") {
		t.Fatalf("cloudflare without api_token: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{"name": "cf", "type": "cloudflare", "api_token": "tok"}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "account_id") {
		t.Fatalf("cloudflare without account_id: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "cf", "type": "cloudflare", "api_token": "tok", "account_id": "acct123", "webhook_username": "herald",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("cloudflare with half webhook pair: %d %s", rec.Code, rec.Body)
	}
	created := createCloudflareProvider(t, r, key, map[string]any{
		"webhook_username": "herald", "webhook_password": "wh-pass",
	})
	rec = jsonRequest(t, r, "GET", "/v1/providers/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "cf-secret-token") || strings.Contains(rec.Body.String(), "acct123") || strings.Contains(rec.Body.String(), "wh-pass") {
		t.Fatalf("get cloudflare provider leaks credentials: %d %s", rec.Code, rec.Body)
	}
}

func TestCloudflareWebhookBounceSuppressesWithBasicAuth(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	provider := createCloudflareProvider(t, r, key, map[string]any{
		"webhook_username": "herald", "webhook_password": "wh-pass",
	})
	id := sentEmailID(t, d, key, "gone@example.com")
	markSent(t, d, id)
	if _, err := d.DB.Exec(context.Background(), `UPDATE emails SET provider = 'cloudflare', provider_message_id = '0101018f-msg-bounced' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	payload := cloudflareBouncePayload(id)

	if rec := postCloudflareWebhook(t, r, provider.ID, payload, "", "", false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no basic auth: %d %s", rec.Code, rec.Body)
	}
	if rec := postCloudflareWebhook(t, r, provider.ID, payload, "herald", "wrong", true); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong basic auth: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "sent" {
		t.Fatalf("status after rejected webhooks = %q, want sent", got)
	}

	rec := postCloudflareWebhook(t, r, provider.ID, payload, "herald", "wh-pass", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("bounce webhook: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "bounced" {
		t.Fatalf("status = %q, want bounced", got)
	}
	if n := suppressionCount(t, d, "gone@example.com"); n != 1 {
		t.Fatalf("suppressions = %d, want 1", n)
	}

	rec = postCloudflareWebhook(t, r, provider.ID, payload, "herald", "wh-pass", true)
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

func TestCloudflareWebhookDeliveryByMessageIDAndUnknown(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	provider := createCloudflareProvider(t, r, key, nil)
	id := sentEmailID(t, d, key, "reader@example.com")
	markSent(t, d, id)
	if _, err := d.DB.Exec(context.Background(), `UPDATE emails SET provider = 'cloudflare', provider_message_id = '0101018f-msg-delivered' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{
		"type": "cf.email.sending.message.delivered",
		"payload": map[string]any{
			"eventId": "0190d0c4-delivered-1", "messageId": "0101018f-msg-delivered",
			"sender": "noreply@example.com", "recipient": "reader@example.com",
			"delivery": map[string]any{"status": "delivered"},
		},
	})
	rec := postCloudflareWebhook(t, r, provider.ID, string(raw), "", "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("delivery webhook: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "delivered" {
		t.Fatalf("status = %q, want delivered", got)
	}

	raw, _ = json.Marshal(map[string]any{
		"type": "cf.email.sending.message.bounced",
		"payload": map[string]any{
			"eventId": "0190d0c4-unknown-1", "messageId": "unknown-msg",
			"recipient": "x@example.com",
			"bounce":    map[string]any{"type": "hard", "reason": "550 5.1.1 User unknown"},
		},
	})
	if rec := postCloudflareWebhook(t, r, provider.ID, string(raw), "", "", false); rec.Code != http.StatusOK {
		t.Fatalf("unknown email webhook: %d %s", rec.Code, rec.Body)
	}
	if rec := postCloudflareWebhook(t, r, "pv_doesnotexist", string(raw), "", "", false); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown provider webhook: %d %s", rec.Code, rec.Body)
	}
	if rec := postCloudflareWebhook(t, r, provider.ID, "{not json", "", "", false); rec.Code != http.StatusBadRequest {
		t.Fatalf("garbage webhook: %d %s", rec.Code, rec.Body)
	}
}
