package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

const resendTestSigningSecret = "whsec_" + "dGVzdC1zaWduaW5nLXNlY3JldA==" // base64("test-signing-secret")

func createResendProvider(t *testing.T, r http.Handler, key string, extra map[string]any) providerResponse {
	t.Helper()
	body := map[string]any{"name": "resend main", "type": "resend", "api_key": "re_test_secret"}
	for k, v := range extra {
		body[k] = v
	}
	rec := jsonRequest(t, r, "POST", "/v1/providers", key, body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create resend provider: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "re_test_secret") {
		t.Fatalf("create response exposes api key: %s", rec.Body)
	}
	var out providerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Type != "resend" || !out.CredentialsSet {
		t.Fatalf("created resend provider: %+v", out)
	}
	return out
}

// resendSvixHeaders signs body the Svix way: base64 HMAC-SHA256 of
// "{svix-id}.{timestamp}.{body}" keyed with the base64-decoded secret.
func resendSvixHeaders(svixID string, ts int64, body []byte) (id, timestamp, signature string) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(resendTestSigningSecret, "whsec_"))
	if err != nil {
		panic(err)
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(svixID + "." + strconv.FormatInt(ts, 10) + "."))
	mac.Write(body)
	return svixID, strconv.FormatInt(ts, 10), "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func postResendWebhook(t *testing.T, r http.Handler, providerID string, body []byte, svixID, ts, sig string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/v1/providers/resend/webhook/"+providerID, strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	if svixID != "" {
		req.Header.Set("svix-id", svixID)
		req.Header.Set("svix-timestamp", ts)
		req.Header.Set("svix-signature", sig)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func resendBounceBody(emailID, recipient string) []byte {
	raw, _ := json.Marshal(map[string]any{
		"type":       "email.bounced",
		"created_at": "2026-01-01T00:00:00Z",
		"data": map[string]any{
			"email_id": "re_bounce1", "to": []string{recipient},
			"tags":   []map[string]string{{"name": "herald_email_id", "value": emailID}},
			"bounce": map[string]any{"type": "Permanent", "message": "550 5.1.1 user unknown"},
		},
	})
	return raw
}

func TestResendProviderValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	// api_key is required for resend.
	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{"name": "rs", "type": "resend"}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "api_key") {
		t.Fatalf("resend without api_key: %d %s", rec.Code, rec.Body)
	}

	created := createResendProvider(t, r, key, map[string]any{
		"signing_key": resendTestSigningSecret,
	})
	ctx := context.Background()
	var sealed []byte
	if err := d.DB.QueryRow(ctx, `SELECT credentials_encrypted FROM providers WHERE id = $1`, created.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sealed), "re_test_secret") || strings.Contains(string(sealed), "test-signing-secret") {
		t.Fatal("resend credential stored in plaintext")
	}
	plain, err := secret.Open(secret.Key{}, sealed)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := store.UnmarshalProviderCredentials(plain)
	if err != nil || creds.APIKey != "re_test_secret" || creds.SigningKey != resendTestSigningSecret {
		t.Fatalf("stored resend credentials = %+v, %v", creds, err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/providers/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "re_test_secret") || strings.Contains(rec.Body.String(), "test-signing-secret") {
		t.Fatalf("get resend provider leaks credentials: %d %s", rec.Code, rec.Body)
	}

	// Rotation merges; an empty api_key is refused.
	rec = jsonRequest(t, r, "PATCH", "/v1/providers/"+created.ID, key, map[string]any{"api_key": ""}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("clear api_key: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/providers/"+created.ID, key, map[string]any{"api_key": "re_rotated"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate resend provider: %d %s", rec.Code, rec.Body)
	}
}

func TestResendWebhookBounceSuppressesWithSvixSignature(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	provider := createResendProvider(t, r, key, map[string]any{"signing_key": resendTestSigningSecret})
	id := sentEmailID(t, d, key, "gone@example.com")
	markSent(t, d, id)
	body := resendBounceBody(id, "gone@example.com")
	now := time.Now().Unix()
	id1, ts1, sig1 := resendSvixHeaders("msg_bounce1", now, body)

	// Unsigned and wrongly-signed deliveries are rejected before
	// anything applies.
	if rec := postResendWebhook(t, r, provider.ID, body, "", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unsigned webhook: %d %s", rec.Code, rec.Body)
	}
	if rec := postResendWebhook(t, r, provider.ID, body, "msg_bounce1", ts1, "v1,bogus"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad signature webhook: %d %s", rec.Code, rec.Body)
	}
	// A correctly signed but stale delivery is rejected too.
	_, tsStale, sigStale := resendSvixHeaders("msg_bounce1", now-3600, body)
	if rec := postResendWebhook(t, r, provider.ID, body, "msg_bounce1", tsStale, sigStale); rec.Code != http.StatusUnauthorized {
		t.Fatalf("stale webhook: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "sent" {
		t.Fatalf("status after rejected webhooks = %q, want sent", got)
	}

	rec := postResendWebhook(t, r, provider.ID, body, id1, ts1, sig1)
	if rec.Code != http.StatusOK {
		t.Fatalf("bounce webhook: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "bounced" {
		t.Fatalf("status = %q, want bounced", got)
	}
	if n := suppressionCount(t, d, "gone@example.com"); n != 1 {
		t.Fatalf("suppressions = %d, want 1", n)
	}

	// A Resend retry with the same svix-id applies once.
	rec = postResendWebhook(t, r, provider.ID, body, id1, ts1, sig1)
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

func TestResendWebhookDeliveredByEmailIDAndUnknown(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	// No signing key: the provider row id is the only credential.
	provider := createResendProvider(t, r, key, nil)
	id := sentEmailID(t, d, key, "reader@example.com")
	markSent(t, d, id)
	if _, err := d.DB.Exec(context.Background(), `UPDATE emails SET provider = 'resend', provider_message_id = 're_byid1' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{
		"type": "email.delivered",
		"data": map[string]any{"email_id": "re_byid1", "to": []string{"reader@example.com"}},
	})
	rec := postResendWebhook(t, r, provider.ID, body, "msg_del1", fmt.Sprint(time.Now().Unix()), "v1,ignored-without-signing-key")
	if rec.Code != http.StatusOK {
		t.Fatalf("delivery webhook: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "delivered" {
		t.Fatalf("status = %q, want delivered", got)
	}

	// Delivery-delayed records an event without a suppression.
	body, _ = json.Marshal(map[string]any{
		"type": "email.delivery_delayed",
		"data": map[string]any{
			"email_id": "re_byid1", "to": []string{"reader@example.com"},
			"tags": []map[string]string{{"name": "herald_email_id", "value": id}},
		},
	})
	if rec := postResendWebhook(t, r, provider.ID, body, "msg_delay1", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("delayed webhook: %d %s", rec.Code, rec.Body)
	}
	if n := suppressionCount(t, d, "reader@example.com"); n != 0 {
		t.Fatalf("suppressions after delay = %d, want 0", n)
	}

	// Unknown correlation is accepted and ignored; unknown provider
	// and garbage JSON are routing errors.
	body = resendBounceBody("em_doesnotexist000000000000", "x@example.com")
	if rec := postResendWebhook(t, r, provider.ID, body, "msg_unknown1", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("unknown email webhook: %d %s", rec.Code, rec.Body)
	}
	var n int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE type = 'email.bounced'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("events written for unknown email: %d", n)
	}
	if rec := postResendWebhook(t, r, "pv_doesnotexist", body, "msg_unknown1", "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown provider webhook: %d %s", rec.Code, rec.Body)
	}
	if rec := postResendWebhook(t, r, provider.ID, []byte("{not json"), "msg_garbage", "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("garbage webhook: %d %s", rec.Code, rec.Body)
	}
}

func TestResendProviderTestConnection(t *testing.T) {
	d := deps(testdb.New(t))
	d.WebhookGuard, _ = netguard.New("127.0.0.1/8,::1/128")
	key := projectAndKey(t, d)
	r := New(d)

	var probeAuth, probePath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		probeAuth = req.Header.Get("Authorization")
		probePath = req.URL.Path
		if probeAuth == "Bearer good-key" {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"object":"list","data":[]}`)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"statusCode":401,"name":"invalid_api_key","message":"no"}`)
	}))
	defer srv.Close()

	good := createResendProvider(t, r, key, map[string]any{"name": "rs good", "api_key": "good-key", "host": srv.URL})
	rec := jsonRequest(t, r, "POST", "/v1/providers/"+good.ID+"/test-connection", key, nil, nil)
	var out providerTestResult
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || !out.OK {
		t.Fatalf("good test-connection: %d %s", rec.Code, rec.Body)
	}
	if probeAuth != "Bearer good-key" || probePath != "/domains" {
		t.Fatalf("probe auth=%q path=%q", probeAuth, probePath)
	}
	bad := createResendProvider(t, r, key, map[string]any{"name": "rs bad", "api_key": "bad-key", "host": srv.URL})
	rec = jsonRequest(t, r, "POST", "/v1/providers/"+bad.ID+"/test-connection", key, nil, nil)
	out = providerTestResult{}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.OK || !strings.Contains(out.Detail, "401") {
		t.Fatalf("bad test-connection: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "bad-key") {
		t.Fatal("test result exposes api key")
	}
}
