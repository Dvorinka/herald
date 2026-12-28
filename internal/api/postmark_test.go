package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func createPostmarkProvider(t *testing.T, r http.Handler, key string, extra map[string]any) providerResponse {
	t.Helper()
	body := map[string]any{"name": "postmark main", "type": "postmark", "server_token": "pm-secret-token"}
	for k, v := range extra {
		body[k] = v
	}
	rec := jsonRequest(t, r, "POST", "/v1/providers", key, body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create postmark provider: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "pm-secret-token") {
		t.Fatalf("create response exposes server token: %s", rec.Body)
	}
	var out providerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Type != "postmark" || !out.CredentialsSet {
		t.Fatalf("created postmark provider: %+v", out)
	}
	return out
}

func postPostmarkWebhook(t *testing.T, r http.Handler, providerID, payload string, basicUser, basicPass string, useBasic bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/v1/providers/postmark/webhook/"+providerID, strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	if useBasic {
		req.SetBasicAuth(basicUser, basicPass)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestPostmarkProviderValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	// server_token is required for postmark.
	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{"name": "pm", "type": "postmark"}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "server_token") {
		t.Fatalf("postmark without token: %d %s", rec.Code, rec.Body)
	}
	// Webhook basic-auth fields must come as a pair.
	rec = jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "pm", "type": "postmark", "server_token": "tok", "webhook_username": "herald",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("postmark with half webhook pair: %d %s", rec.Code, rec.Body)
	}

	created := createPostmarkProvider(t, r, key, map[string]any{
		"message_stream": "outbound-test", "webhook_username": "herald", "webhook_password": "wh-pass",
	})
	// Stored credentials round-trip sealed and are never returned.
	ctx := context.Background()
	var sealed []byte
	if err := d.DB.QueryRow(ctx, `SELECT credentials_encrypted FROM providers WHERE id = $1`, created.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sealed), "pm-secret-token") {
		t.Fatal("server token stored in plaintext")
	}
	plain, err := secret.Open(secret.Key{}, sealed)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := store.UnmarshalProviderCredentials(plain)
	if err != nil || creds.ServerToken != "pm-secret-token" || creds.MessageStream != "outbound-test" || creds.WebhookUsername != "herald" || creds.WebhookPassword != "wh-pass" {
		t.Fatalf("stored postmark credentials = %+v, %v", creds, err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/providers/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "pm-secret-token") || strings.Contains(rec.Body.String(), "wh-pass") {
		t.Fatalf("get postmark provider leaks credentials: %d %s", rec.Code, rec.Body)
	}

	// Rotation merges; clearing one webhook field alone is refused.
	rec = jsonRequest(t, r, "PATCH", "/v1/providers/"+created.ID, key, map[string]any{"webhook_password": ""}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("clear half webhook pair: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/providers/"+created.ID, key, map[string]any{"server_token": "rotated-token"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate token: %d %s", rec.Code, rec.Body)
	}
	if err := d.DB.QueryRow(ctx, `SELECT credentials_encrypted FROM providers WHERE id = $1`, created.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	plain, _ = secret.Open(secret.Key{}, sealed)
	creds, _ = store.UnmarshalProviderCredentials(plain)
	if creds.ServerToken != "rotated-token" || creds.WebhookUsername != "herald" {
		t.Fatalf("after rotation credentials = %+v", creds)
	}
}

func TestPostmarkWebhookBounceSuppressesWithBasicAuth(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	provider := createPostmarkProvider(t, r, key, map[string]any{
		"webhook_username": "herald", "webhook_password": "wh-pass",
	})
	id := sentEmailID(t, d, key, "gone@example.com")
	markSent(t, d, id)
	payload := func() string {
		raw, _ := json.Marshal(map[string]any{
			"RecordType": "Bounce", "MessageID": "pm-bounce-1", "Recipient": "gone@example.com",
			"Tag": id, "Type": "HardBounce", "Details": "550 5.1.1 user unknown",
		})
		return string(raw)
	}

	// Missing and wrong Basic Auth are rejected before anything applies.
	if rec := postPostmarkWebhook(t, r, provider.ID, payload(), "", "", false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no basic auth: %d %s", rec.Code, rec.Body)
	}
	if rec := postPostmarkWebhook(t, r, provider.ID, payload(), "herald", "wrong", true); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong basic auth: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "sent" {
		t.Fatalf("status after rejected webhooks = %q, want sent", got)
	}

	rec := postPostmarkWebhook(t, r, provider.ID, payload(), "herald", "wh-pass", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("bounce webhook: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "bounced" {
		t.Fatalf("status = %q, want bounced", got)
	}
	if n := suppressionCount(t, d, "gone@example.com"); n != 1 {
		t.Fatalf("suppressions = %d, want 1", n)
	}

	// A Postmark retry of the same MessageID applies once.
	rec = postPostmarkWebhook(t, r, provider.ID, payload(), "herald", "wh-pass", true)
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

func TestPostmarkWebhookDeliveryOpenClickWithoutAuthConfig(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	provider := createPostmarkProvider(t, r, key, nil)
	id := sentEmailID(t, d, key, "reader@example.com")
	markSent(t, d, id)

	post := func(recordType, msgID string, extra map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		body := map[string]any{
			"RecordType": recordType, "MessageID": msgID,
			"Recipient": "reader@example.com", "Tag": id,
		}
		for k, v := range extra {
			body[k] = v
		}
		raw, _ := json.Marshal(body)
		return postPostmarkWebhook(t, r, provider.ID, string(raw), "", "", false)
	}
	if rec := post("Delivery", "pm-del-1", nil); rec.Code != http.StatusOK {
		t.Fatalf("delivery webhook: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "delivered" {
		t.Fatalf("status = %q, want delivered", got)
	}
	if rec := post("Open", "pm-open-1", map[string]any{"UserAgent": "TestAgent"}); rec.Code != http.StatusOK {
		t.Fatalf("open webhook: %d %s", rec.Code, rec.Body)
	}
	if rec := post("Click", "pm-click-1", map[string]any{"OriginalLink": "https://example.com/x", "ClickedLink": "https://example.com/x"}); rec.Code != http.StatusOK {
		t.Fatalf("click webhook: %d %s", rec.Code, rec.Body)
	}
	for _, typ := range []string{"email.opened", "email.clicked"} {
		var n int
		if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE type = $1 AND subject_id = $2`, typ, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("%s events = %d, want 1", typ, n)
		}
	}
	// Correlation by Postmark MessageID when Tag is absent also lands.
	id2 := sentEmailID(t, d, key, "second@example.com")
	markSent(t, d, id2)
	if _, err := d.DB.Exec(context.Background(), `UPDATE emails SET provider = 'postmark', provider_message_id = 'pm-by-id' WHERE id = $1`, id2); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"RecordType": "Delivery", "MessageID": "pm-by-id", "Recipient": "second@example.com"})
	if rec := postPostmarkWebhook(t, r, provider.ID, string(raw), "", "", false); rec.Code != http.StatusOK {
		t.Fatalf("delivery by message id: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id2); got != "delivered" {
		t.Fatalf("by-id status = %q, want delivered", got)
	}
}

func TestPostmarkWebhookUnknownSafeAnd404(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	provider := createPostmarkProvider(t, r, key, nil)

	raw, _ := json.Marshal(map[string]any{
		"RecordType": "Bounce", "MessageID": "pm-unknown-1",
		"Recipient": "x@example.com", "Tag": "em_doesnotexist000000000000", "Type": "HardBounce",
	})
	rec := postPostmarkWebhook(t, r, provider.ID, string(raw), "", "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("unknown tag webhook: %d %s", rec.Code, rec.Body)
	}
	var n int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE type = 'email.bounced'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("events written for unknown email: %d", n)
	}
	if rec := postPostmarkWebhook(t, r, "pv_doesnotexist", string(raw), "", "", false); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown provider webhook: %d %s", rec.Code, rec.Body)
	}
	// Garbage JSON is a 400, stores nothing.
	rec = postPostmarkWebhook(t, r, provider.ID, "{not json", "", "", false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("garbage webhook: %d %s", rec.Code, rec.Body)
	}
}

func TestPostmarkProviderTestConnection(t *testing.T) {
	d := deps(testdb.New(t))
	d.WebhookGuard, _ = netguard.New("127.0.0.1/8,::1/128")
	key := projectAndKey(t, d)
	r := New(d)

	var probeToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		probeToken = req.Header.Get("X-Postmark-Server-Token")
		if probeToken == "good-token" && req.URL.Path == "/server" {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"ID":1}`)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"Message":"bad token"}`)
	}))
	defer srv.Close()

	good := createPostmarkProvider(t, r, key, map[string]any{"name": "pm good", "server_token": "good-token", "host": srv.URL})
	// createPostmarkProvider defaults the name; rename collision guard is
	// by name, so the second create below uses its own name via extra.
	rec := jsonRequest(t, r, "POST", "/v1/providers/"+good.ID+"/test-connection", key, nil, nil)
	var out providerTestResult
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || !out.OK {
		t.Fatalf("good test-connection: %d %s", rec.Code, rec.Body)
	}
	if probeToken != "good-token" {
		t.Fatalf("probe token = %q", probeToken)
	}
	bad := createPostmarkProvider(t, r, key, map[string]any{"name": "pm bad", "server_token": "bad-token", "host": srv.URL})
	rec = jsonRequest(t, r, "POST", "/v1/providers/"+bad.ID+"/test-connection", key, nil, nil)
	out = providerTestResult{}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.OK || !strings.Contains(out.Detail, "401") {
		t.Fatalf("bad test-connection: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "bad-token") {
		t.Fatalf("test result exposes token: %s", rec.Body)
	}
}
