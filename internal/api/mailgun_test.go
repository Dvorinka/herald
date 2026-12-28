package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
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

func createMailgunProvider(t *testing.T, r http.Handler, key string, extra map[string]any) providerResponse {
	t.Helper()
	body := map[string]any{"name": "mailgun main", "type": "mailgun", "api_key": "key-secret-token"}
	for k, v := range extra {
		body[k] = v
	}
	rec := jsonRequest(t, r, "POST", "/v1/providers", key, body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create mailgun provider: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "key-secret-token") {
		t.Fatalf("create response exposes api key: %s", rec.Body)
	}
	var out providerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Type != "mailgun" || !out.CredentialsSet {
		t.Fatalf("created mailgun provider: %+v", out)
	}
	return out
}

func mailgunSignedPayload(t *testing.T, signingKey string, body map[string]any) string {
	t.Helper()
	ts, token := "1700000000", "tok-abc"
	mac := hmac.New(sha256.New, []byte(signingKey))
	mac.Write([]byte(ts + token))
	body["signature"] = map[string]string{"timestamp": ts, "token": token, "signature": hex.EncodeToString(mac.Sum(nil))}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func mailgunEventBody(id, emailID, recipient string) map[string]any {
	return map[string]any{"event-data": map[string]any{
		"id": id, "event": "failed", "timestamp": 1700000000.5,
		"recipient": recipient, "domain": "mg.example.com",
		"tags":     []string{emailID},
		"severity": "permanent", "reason": "bounce",
		"delivery-status": map[string]any{"code": 550, "message": "550 5.1.1 user unknown"},
		"message":         map[string]any{"headers": map[string]string{"Message-Id": "<mg-bounce-1>"}},
	}}
}

func postMailgunWebhook(t *testing.T, r http.Handler, providerID, payload string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/v1/providers/mailgun/webhook/"+providerID, strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestMailgunProviderValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	// api_key is required for mailgun.
	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{"name": "mg", "type": "mailgun"}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "api_key") {
		t.Fatalf("mailgun without api_key: %d %s", rec.Code, rec.Body)
	}

	created := createMailgunProvider(t, r, key, map[string]any{
		"signing_key": "sign-secret", "domain": "mg.example.com",
	})
	ctx := context.Background()
	var sealed []byte
	if err := d.DB.QueryRow(ctx, `SELECT credentials_encrypted FROM providers WHERE id = $1`, created.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sealed), "key-secret-token") || strings.Contains(string(sealed), "sign-secret") {
		t.Fatal("mailgun credential stored in plaintext")
	}
	plain, err := secret.Open(secret.Key{}, sealed)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := store.UnmarshalProviderCredentials(plain)
	if err != nil || creds.APIKey != "key-secret-token" || creds.SigningKey != "sign-secret" || creds.Domain != "mg.example.com" {
		t.Fatalf("stored mailgun credentials = %+v, %v", creds, err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/providers/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "key-secret-token") || strings.Contains(rec.Body.String(), "sign-secret") {
		t.Fatalf("get mailgun provider leaks credentials: %d %s", rec.Code, rec.Body)
	}

	// Rotation merges; an empty api_key is refused, signing_key clears.
	rec = jsonRequest(t, r, "PATCH", "/v1/providers/"+created.ID, key, map[string]any{"api_key": ""}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("clear api_key: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/providers/"+created.ID, key, map[string]any{"api_key": "rotated-key", "signing_key": ""}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate mailgun provider: %d %s", rec.Code, rec.Body)
	}
	if err := d.DB.QueryRow(ctx, `SELECT credentials_encrypted FROM providers WHERE id = $1`, created.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	plain, _ = secret.Open(secret.Key{}, sealed)
	creds, _ = store.UnmarshalProviderCredentials(plain)
	if creds.APIKey != "rotated-key" || creds.SigningKey != "" || creds.Domain != "mg.example.com" {
		t.Fatalf("after rotation credentials = %+v", creds)
	}
}

func TestMailgunWebhookBounceSuppressesWithSignature(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	provider := createMailgunProvider(t, r, key, map[string]any{"signing_key": "sign-secret"})
	id := sentEmailID(t, d, key, "gone@example.com")
	markSent(t, d, id)
	payload := func() string {
		return mailgunSignedPayload(t, "sign-secret", mailgunEventBody("evt-bounce-1", id, "gone@example.com"))
	}

	// A payload without (or with a bad) signature is rejected before
	// anything applies: unsigned body, and a body signed with another key.
	unsigned, _ := json.Marshal(mailgunEventBody("evt-bounce-1", id, "gone@example.com"))
	if rec := postMailgunWebhook(t, r, provider.ID, string(unsigned)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unsigned webhook: %d %s", rec.Code, rec.Body)
	}
	wrongKey := mailgunSignedPayload(t, "other-key", mailgunEventBody("evt-bounce-1", id, "gone@example.com"))
	if rec := postMailgunWebhook(t, r, provider.ID, wrongKey); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong-key webhook: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "sent" {
		t.Fatalf("status after rejected webhooks = %q, want sent", got)
	}

	rec := postMailgunWebhook(t, r, provider.ID, payload())
	if rec.Code != http.StatusOK {
		t.Fatalf("bounce webhook: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "bounced" {
		t.Fatalf("status = %q, want bounced", got)
	}
	if n := suppressionCount(t, d, "gone@example.com"); n != 1 {
		t.Fatalf("suppressions = %d, want 1", n)
	}

	// A Mailgun retry of the same event id applies once.
	rec = postMailgunWebhook(t, r, provider.ID, payload())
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

func TestMailgunWebhookDeliveredOpenClickAndTemporaryWithoutSigningKey(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	provider := createMailgunProvider(t, r, key, nil)
	id := sentEmailID(t, d, key, "reader@example.com")
	markSent(t, d, id)

	post := func(eventID, kind string, mutate func(*map[string]any)) *httptest.ResponseRecorder {
		t.Helper()
		body := map[string]any{"event-data": map[string]any{
			"id": eventID, "event": kind, "timestamp": 1700000000.5,
			"recipient": "reader@example.com", "domain": "mg.example.com",
			"tags":    []string{id},
			"message": map[string]any{"headers": map[string]string{"Message-Id": "<mg-read-1>"}},
		}}
		if mutate != nil {
			mutate(&body)
		}
		raw, _ := json.Marshal(body)
		return postMailgunWebhook(t, r, provider.ID, string(raw))
	}
	if rec := post("evt-del-1", "delivered", nil); rec.Code != http.StatusOK {
		t.Fatalf("delivery webhook: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "delivered" {
		t.Fatalf("status = %q, want delivered", got)
	}
	if rec := post("evt-open-1", "opened", func(b *map[string]any) {
		(*b)["event-data"].(map[string]any)["user-agent"] = "TestAgent"
	}); rec.Code != http.StatusOK {
		t.Fatalf("open webhook: %d %s", rec.Code, rec.Body)
	}
	if rec := post("evt-click-1", "clicked", func(b *map[string]any) {
		(*b)["event-data"].(map[string]any)["click"] = map[string]any{"url": "https://example.com/x"}
	}); rec.Code != http.StatusOK {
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
	// A temporary failure after delivery is recorded as delayed audit
	// data and never regresses the delivered status.
	if rec := post("evt-temp-1", "failed", func(b *map[string]any) {
		ed := (*b)["event-data"].(map[string]any)
		ed["severity"] = "temporary"
		ed["delivery-status"] = map[string]any{"code": 451, "message": "451 try later"}
	}); rec.Code != http.StatusOK {
		t.Fatalf("temporary failure webhook: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "delivered" {
		t.Fatalf("status after temporary failure = %q, want delivered", got)
	}
	// Unsubscribed is accepted and ignored (no topic context).
	if rec := post("evt-unsub-1", "unsubscribed", nil); rec.Code != http.StatusOK {
		t.Fatalf("unsubscribed webhook: %d %s", rec.Code, rec.Body)
	}
	if n := suppressionCount(t, d, "reader@example.com"); n != 0 {
		t.Fatalf("suppressions after unsubscribe = %d, want 0", n)
	}
	// Correlation by Mailgun message id when tags are absent also lands.
	id2 := sentEmailID(t, d, key, "second@example.com")
	markSent(t, d, id2)
	if _, err := d.DB.Exec(context.Background(), `UPDATE emails SET provider = 'mailgun', provider_message_id = 'mg-by-id' WHERE id = $1`, id2); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"event-data": map[string]any{
		"id": "evt-by-id", "event": "delivered", "recipient": "second@example.com",
		"message": map[string]any{"headers": map[string]string{"Message-Id": "<mg-by-id>"}},
	}})
	if rec := postMailgunWebhook(t, r, provider.ID, string(raw)); rec.Code != http.StatusOK {
		t.Fatalf("delivery by message id: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id2); got != "delivered" {
		t.Fatalf("by-id status = %q, want delivered", got)
	}
}

func TestMailgunWebhookUnknownSafeAnd404(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	provider := createMailgunProvider(t, r, key, nil)

	raw, _ := json.Marshal(mailgunEventBody("evt-unknown-1", "em_doesnotexist000000000000", "x@example.com"))
	rec := postMailgunWebhook(t, r, provider.ID, string(raw))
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
	if rec := postMailgunWebhook(t, r, "pv_doesnotexist", string(raw)); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown provider webhook: %d %s", rec.Code, rec.Body)
	}
	// Garbage JSON is a 400, stores nothing.
	rec = postMailgunWebhook(t, r, provider.ID, "{not json")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("garbage webhook: %d %s", rec.Code, rec.Body)
	}
}

func TestMailgunProviderTestConnection(t *testing.T) {
	d := deps(testdb.New(t))
	d.WebhookGuard, _ = netguard.New("127.0.0.1/8,::1/128")
	key := projectAndKey(t, d)
	r := New(d)

	var probeUser, probePass, probePath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		probeUser, probePass, _ = req.BasicAuth()
		probePath = req.URL.Path
		if probePass == "good-key" {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"domain":"mg.example.com"}`)
			return
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"message":"Forbidden"}`)
	}))
	defer srv.Close()

	good := createMailgunProvider(t, r, key, map[string]any{"name": "mg good", "api_key": "good-key", "domain": "mg.example.com", "host": srv.URL})
	rec := jsonRequest(t, r, "POST", "/v1/providers/"+good.ID+"/test-connection", key, nil, nil)
	var out providerTestResult
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || !out.OK {
		t.Fatalf("good test-connection: %d %s", rec.Code, rec.Body)
	}
	if probeUser != "api" || probePass != "good-key" || probePath != "/v3/domains/mg.example.com" {
		t.Fatalf("probe user=%q pass=%q path=%q", probeUser, probePass, probePath)
	}
	bad := createMailgunProvider(t, r, key, map[string]any{"name": "mg bad", "api_key": "bad-key", "host": srv.URL})
	rec = jsonRequest(t, r, "POST", "/v1/providers/"+bad.ID+"/test-connection", key, nil, nil)
	out = providerTestResult{}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.OK || !strings.Contains(out.Detail, "403") {
		t.Fatalf("bad test-connection: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "bad-key") {
		t.Fatalf("test result exposes api key: %s", rec.Body)
	}
}
