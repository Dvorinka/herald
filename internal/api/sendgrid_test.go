package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// sendgridWebhookKeys generates the P-256 key pair the webhook tests
// sign with, returning the private key and the base64 DER public key
// stored on the provider row.
func sendgridWebhookKeys(t *testing.T) (*ecdsa.PrivateKey, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return key, base64.StdEncoding.EncodeToString(pubDER)
}

// signSendGridWebhook mirrors SendGrid: ECDSA over timestamp+body,
// ASN.1 DER signature, base64-encoded.
func signSendGridWebhook(t *testing.T, key *ecdsa.PrivateKey, timestamp string, body []byte) string {
	t.Helper()
	digest := sha256.Sum256([]byte(timestamp + string(body)))
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	type ecdsaSig struct{ R, S *big.Int }
	der, err := asn1.Marshal(ecdsaSig{r, s})
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

func createSendGridProvider(t *testing.T, r http.Handler, key string, extra map[string]any) providerResponse {
	t.Helper()
	body := map[string]any{"name": "sendgrid main", "type": "sendgrid", "api_key": "sg-secret-key"}
	for k, v := range extra {
		body[k] = v
	}
	rec := jsonRequest(t, r, "POST", "/v1/providers", key, body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create sendgrid provider: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "sg-secret-key") {
		t.Fatalf("create response exposes api key: %s", rec.Body)
	}
	var out providerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Type != "sendgrid" || !out.CredentialsSet {
		t.Fatalf("created sendgrid provider: %+v", out)
	}
	return out
}

func sendgridEventBody(event, sgEventID, sgMessageID, emailID, recipient string, extra map[string]any) []byte {
	obj := map[string]any{
		"event": event, "email": recipient, "timestamp": 1700000000,
		"sg_event_id": sgEventID, "sg_message_id": sgMessageID,
	}
	if emailID != "" {
		obj["custom_args"] = map[string]string{"herald_email_id": emailID}
	}
	for k, v := range extra {
		obj[k] = v
	}
	raw, _ := json.Marshal([]map[string]any{obj})
	return raw
}

func postSendGridWebhook(t *testing.T, r http.Handler, providerID string, payload []byte, key *ecdsa.PrivateKey, valid bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/v1/providers/sendgrid/webhook/"+providerID, strings.NewReader(string(payload)))
	req.Header.Set("Content-Type", "application/json")
	if key != nil {
		ts := "1700000000"
		signKey := key
		if !valid {
			other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			signKey = other
		}
		req.Header.Set("X-Twilio-Email-Event-Webhook-Timestamp", ts)
		req.Header.Set("X-Twilio-Email-Event-Webhook-Signature", signSendGridWebhook(t, signKey, ts, payload))
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestSendGridProviderValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	// api_key is required for sendgrid; public_key is optional.
	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{"name": "sg", "type": "sendgrid"}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "api_key") {
		t.Fatalf("sendgrid without api_key: %d %s", rec.Code, rec.Body)
	}

	_, pub := sendgridWebhookKeys(t)
	created := createSendGridProvider(t, r, key, map[string]any{"public_key": pub})
	ctx := context.Background()
	var sealed []byte
	if err := d.DB.QueryRow(ctx, `SELECT credentials_encrypted FROM providers WHERE id = $1`, created.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sealed), "sg-secret-key") || strings.Contains(string(sealed), pub) {
		t.Fatal("sendgrid credential stored in plaintext")
	}
	plain, err := secret.Open(secret.Key{}, sealed)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := store.UnmarshalProviderCredentials(plain)
	if err != nil || creds.APIKey != "sg-secret-key" || creds.WebhookPublicKey != pub {
		t.Fatalf("stored sendgrid credentials = %+v, %v", creds, err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/providers/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "sg-secret-key") || strings.Contains(rec.Body.String(), pub) {
		t.Fatalf("get sendgrid provider leaks credentials: %d %s", rec.Code, rec.Body)
	}

	// Rotation merges; an empty api_key is refused, public_key clears.
	rec = jsonRequest(t, r, "PATCH", "/v1/providers/"+created.ID, key, map[string]any{"api_key": ""}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("clear api_key: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/providers/"+created.ID, key, map[string]any{"api_key": "rotated-key", "public_key": ""}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate sendgrid provider: %d %s", rec.Code, rec.Body)
	}
	if err := d.DB.QueryRow(ctx, `SELECT credentials_encrypted FROM providers WHERE id = $1`, created.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	plain, _ = secret.Open(secret.Key{}, sealed)
	creds, _ = store.UnmarshalProviderCredentials(plain)
	if creds.APIKey != "rotated-key" || creds.WebhookPublicKey != "" {
		t.Fatalf("after rotation credentials = %+v", creds)
	}

	// A provider without a public_key is fine (row-id-only webhook auth).
	bare := createSendGridProvider(t, r, key, map[string]any{"name": "sg bare"})
	rec = jsonRequest(t, r, "GET", "/v1/providers/"+bare.ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get bare sendgrid provider: %d %s", rec.Code, rec.Body)
	}
}

func TestSendGridWebhookBounceSuppressesWithSignature(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	priv, pub := sendgridWebhookKeys(t)
	provider := createSendGridProvider(t, r, key, map[string]any{"public_key": pub})
	id := sentEmailID(t, d, key, "gone@example.com")
	markSent(t, d, id)
	payload := func() []byte {
		return sendgridEventBody("bounce", "evt-bounce-1", "sg-msg-1", id, "gone@example.com", map[string]any{
			"status": "5.1.1", "reason": "550 5.1.1 user unknown",
		})
	}

	// No signature headers and a wrong-key signature are both rejected
	// before anything applies.
	if rec := postSendGridWebhook(t, r, provider.ID, payload(), nil, true); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unsigned webhook: %d %s", rec.Code, rec.Body)
	}
	if rec := postSendGridWebhook(t, r, provider.ID, payload(), priv, false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong-key webhook: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "sent" {
		t.Fatalf("status after rejected webhooks = %q, want sent", got)
	}

	rec := postSendGridWebhook(t, r, provider.ID, payload(), priv, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("bounce webhook: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "bounced" {
		t.Fatalf("status = %q, want bounced", got)
	}
	if n := suppressionCount(t, d, "gone@example.com"); n != 1 {
		t.Fatalf("suppressions = %d, want 1", n)
	}

	// A SendGrid retry of the same sg_event_id applies once.
	rec = postSendGridWebhook(t, r, provider.ID, payload(), priv, true)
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

func TestSendGridWebhookDeliveredOpenClickAndIgnoredWithoutPublicKey(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	provider := createSendGridProvider(t, r, key, nil)
	id := sentEmailID(t, d, key, "reader@example.com")
	markSent(t, d, id)

	post := func(event, sgEventID string, extra map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		return postSendGridWebhook(t, r, provider.ID, sendgridEventBody(event, sgEventID, "sg-read-1", id, "reader@example.com", extra), nil, true)
	}
	if rec := post("delivered", "evt-del-1", nil); rec.Code != http.StatusOK {
		t.Fatalf("delivery webhook: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "delivered" {
		t.Fatalf("status = %q, want delivered", got)
	}
	if rec := post("open", "evt-open-1", map[string]any{"useragent": "TestAgent"}); rec.Code != http.StatusOK {
		t.Fatalf("open webhook: %d %s", rec.Code, rec.Body)
	}
	if rec := post("click", "evt-click-1", map[string]any{"url": "https://example.com/x"}); rec.Code != http.StatusOK {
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
	// Deferred is recorded as delayed audit data and never regresses
	// the delivered status; unsubscribe is accepted and ignored.
	if rec := post("deferred", "evt-def-1", map[string]any{"reason": "450 try later"}); rec.Code != http.StatusOK {
		t.Fatalf("deferred webhook: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "delivered" {
		t.Fatalf("status after deferred = %q, want delivered", got)
	}
	if rec := post("group_unsubscribe", "evt-unsub-1", nil); rec.Code != http.StatusOK {
		t.Fatalf("group unsubscribe webhook: %d %s", rec.Code, rec.Body)
	}
	if n := suppressionCount(t, d, "reader@example.com"); n != 0 {
		t.Fatalf("suppressions after unsubscribe = %d, want 0", n)
	}
	// Correlation by sg_message_id when custom_args are absent also
	// lands, including when SendGrid appended a ".filter" suffix.
	id2 := sentEmailID(t, d, key, "second@example.com")
	markSent(t, d, id2)
	if _, err := d.DB.Exec(context.Background(), `UPDATE emails SET provider = 'sendgrid', provider_message_id = 'sg-by-id' WHERE id = $1`, id2); err != nil {
		t.Fatal(err)
	}
	raw := sendgridEventBody("delivered", "evt-by-id", "sg-by-id.filter.xyz", "", "second@example.com", nil)
	if rec := postSendGridWebhook(t, r, provider.ID, raw, nil, true); rec.Code != http.StatusOK {
		t.Fatalf("delivery by message id: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id2); got != "delivered" {
		t.Fatalf("by-id status = %q, want delivered", got)
	}
}

func TestSendGridWebhookUnknownSafeAnd404(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	provider := createSendGridProvider(t, r, key, nil)

	raw := sendgridEventBody("bounce", "evt-unknown-1", "sg-unknown", "em_doesnotexist000000000000", "x@example.com", map[string]any{"status": "5.1.1"})
	rec := postSendGridWebhook(t, r, provider.ID, raw, nil, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("unknown email webhook: %d %s", rec.Code, rec.Body)
	}
	var n int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE type = 'email.bounced'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("events written for unknown email: %d", n)
	}
	if rec := postSendGridWebhook(t, r, "pv_doesnotexist", raw, nil, true); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown provider webhook: %d %s", rec.Code, rec.Body)
	}
	// Garbage JSON is a 400, stores nothing.
	rec = postSendGridWebhook(t, r, provider.ID, []byte("{not json"), nil, true)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("garbage webhook: %d %s", rec.Code, rec.Body)
	}
}

func TestSendGridProviderTestConnection(t *testing.T) {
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
			_, _ = io.WriteString(w, `{"scopes":["mail.send"]}`)
			return
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"errors":[{"message":"authorization failure"}]}`)
	}))
	defer srv.Close()

	good := createSendGridProvider(t, r, key, map[string]any{"name": "sg good", "api_key": "good-key", "host": srv.URL})
	rec := jsonRequest(t, r, "POST", "/v1/providers/"+good.ID+"/test-connection", key, nil, nil)
	var out providerTestResult
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || !out.OK {
		t.Fatalf("good test-connection: %d %s", rec.Code, rec.Body)
	}
	if probeAuth != "Bearer good-key" || probePath != "/v3/scopes" {
		t.Fatalf("probe auth=%q path=%q", probeAuth, probePath)
	}
	bad := createSendGridProvider(t, r, key, map[string]any{"name": "sg bad", "api_key": "bad-key", "host": srv.URL})
	rec = jsonRequest(t, r, "POST", "/v1/providers/"+bad.ID+"/test-connection", key, nil, nil)
	out = providerTestResult{}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.OK || !strings.Contains(out.Detail, "403") {
		t.Fatalf("bad test-connection: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "bad-key") {
		t.Fatalf("test result exposes api key: %s", rec.Body)
	}
}
