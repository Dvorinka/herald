package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/testdb"
)

func pushRSAKeyPEM(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func pushECKeyPEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))
}

type pushSenderResp struct {
	ID       string         `json:"id"`
	Kind     string         `json:"kind"`
	Name     string         `json:"name"`
	Enabled  bool           `json:"enabled"`
	CredsSet bool           `json:"credentials_set"`
	Config   map[string]any `json:"config"`
}

func decodeSender(t *testing.T, rec *httptest.ResponseRecorder) pushSenderResp {
	t.Helper()
	var out pushSenderResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode sender: %v (%s)", err, rec.Body)
	}
	return out
}

func TestPushSendersCRUDAndDeviceSubs(t *testing.T) {
	// No VAPID on this instance: WebPush sends must refuse, FCM sends queue.
	d := deps(testdb.New(t))
	allowLocal, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	d.WebhookGuard = allowLocal
	key := projectAndKey(t, d)
	r := New(d)
	rsaPEM := pushRSAKeyPEM(t)
	ecPEM := pushECKeyPEM(t)

	// Create FCM sender; credentials never returned.
	rec := jsonRequest(t, r, "POST", "/v1/push/senders", key, map[string]any{
		"name": "Acme Android", "kind": "fcm",
		"config":      map[string]any{"project_id": "acme-mobile"},
		"credentials": map[string]any{"service_account_email": "svc@acme.iam.gserviceaccount.com", "private_key": rsaPEM},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create fcm sender: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "PRIVATE KEY") || strings.Contains(rec.Body.String(), "svc@acme") {
		t.Fatalf("sender response leaks credentials: %s", rec.Body)
	}
	fcm := decodeSender(t, rec)
	if !fcm.CredsSet || fcm.Kind != "fcm" {
		t.Fatalf("fcm sender=%+v", fcm)
	}

	// Invalid: fcm without project_id.
	rec = jsonRequest(t, r, "POST", "/v1/push/senders", key, map[string]any{
		"name": "Bad", "kind": "fcm", "config": map[string]any{},
		"credentials": map[string]any{"service_account_email": "a@b.c", "private_key": rsaPEM},
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid fcm sender: %d %s", rec.Code, rec.Body)
	}
	// Invalid: apns with an RSA key instead of EC.
	rec = jsonRequest(t, r, "POST", "/v1/push/senders", key, map[string]any{
		"name": "Bad APNs", "kind": "apns",
		"config":      map[string]any{"team_id": "T1", "key_id": "K1", "bundle_id": "com.example.app"},
		"credentials": map[string]any{"private_key": rsaPEM},
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("apns with RSA key: %d %s", rec.Code, rec.Body)
	}

	// Create APNs sender.
	rec = jsonRequest(t, r, "POST", "/v1/push/senders", key, map[string]any{
		"name": "Acme iOS", "kind": "apns",
		"config":      map[string]any{"team_id": "TEAM1", "key_id": "KEY1", "bundle_id": "com.example.app", "production": true},
		"credentials": map[string]any{"private_key": ecPEM},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create apns sender: %d %s", rec.Code, rec.Body)
	}
	apns := decodeSender(t, rec)
	if apns.Config["bundle_id"] != "com.example.app" {
		t.Fatalf("apns config=%v", apns.Config)
	}

	// APNs probe is local-only (signs a JWT, no network).
	rec = jsonRequest(t, r, "POST", "/v1/push/senders/"+apns.ID+"/test", key, map[string]any{}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("apns probe: %d %s", rec.Code, rec.Body)
	}

	// FCM probe exchanges a token against a fake OAuth endpoint.
	tokSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"ya29.mock","expires_in":3600}`))
	}))
	defer tokSrv.Close()
	rec = jsonRequest(t, r, "POST", "/v1/push/senders", key, map[string]any{
		"name": "Probeable", "kind": "fcm",
		"config":      map[string]any{"project_id": "acme-mobile"},
		"credentials": map[string]any{"client_email": "svc@acme.iam.gserviceaccount.com", "private_key": rsaPEM, "token_uri": tokSrv.URL + "/token"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create probe sender: %d %s", rec.Code, rec.Body)
	}
	probe := decodeSender(t, rec)
	rec = jsonRequest(t, r, "POST", "/v1/push/senders/"+probe.ID+"/test", key, map[string]any{}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("fcm probe: %d %s", rec.Code, rec.Body)
	}
	// Clean up the probe sender (no subscriptions bound).
	rec = jsonRequest(t, r, "DELETE", "/v1/push/senders/"+probe.ID, key, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete probe sender: %d %s", rec.Code, rec.Body)
	}

	// --- subscription shape matrix ---
	fx := newPushFixture(t)
	// URL endpoint + sender_id -> 400.
	rec = jsonRequest(t, r, "POST", "/v1/push/subscriptions", key, map[string]any{
		"endpoint": "https://push.example/x", "sender_id": fcm.ID,
		"keys": map[string]any{"p256dh": fx.subP256DH, "auth": fx.subAuthB64},
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("url+sender: %d %s", rec.Code, rec.Body)
	}
	// Token endpoint without sender_id -> 400.
	rec = jsonRequest(t, r, "POST", "/v1/push/subscriptions", key, map[string]any{
		"endpoint": "fcm-token-123",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("token without sender: %d %s", rec.Code, rec.Body)
	}
	// Token + unknown sender -> 404.
	rec = jsonRequest(t, r, "POST", "/v1/push/subscriptions", key, map[string]any{
		"endpoint": "fcm-token-123", "sender_id": "pushsnd_nope",
	}, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("token unknown sender: %d %s", rec.Code, rec.Body)
	}
	// Token + fcm sender -> 201 with sender_id echoed.
	rec = jsonRequest(t, r, "POST", "/v1/push/subscriptions", key, map[string]any{
		"endpoint": "fcm-token-123", "sender_id": fcm.ID, "user_agent": "Acme Android",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("fcm subscription: %d %s", rec.Code, rec.Body)
	}
	var fcmSub struct {
		ID       string  `json:"id"`
		SenderID *string `json:"sender_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &fcmSub); err != nil {
		t.Fatal(err)
	}
	if fcmSub.SenderID == nil || *fcmSub.SenderID != fcm.ID {
		t.Fatalf("fcm sub sender_id=%v want %s", fcmSub.SenderID, fcm.ID)
	}

	// WebPush subscription on this VAPID-less instance still registers.
	webSub := fx.subscribe(t, r, key, "https://push.example/web1")

	// --- send routing ---
	// WebPush send without VAPID -> 400 push_not_configured.
	rec = jsonRequest(t, r, "POST", "/v1/push/messages", key, map[string]any{
		"subscription_id": webSub.ID, "title": "Hi", "body": "There",
	}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "push_not_configured") {
		t.Fatalf("webpush send unconfigured: %d %s", rec.Code, rec.Body)
	}
	// FCM send queues without VAPID, sender derived from subscription.
	rec = jsonRequest(t, r, "POST", "/v1/push/messages", key, map[string]any{
		"subscription_id": fcmSub.ID, "title": "Order shipped", "body": "On its way",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("fcm send: %d %s", rec.Code, rec.Body)
	}
	var fcmMsg struct {
		ID       string  `json:"id"`
		SenderID *string `json:"sender_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &fcmMsg); err != nil {
		t.Fatal(err)
	}
	if fcmMsg.SenderID == nil || *fcmMsg.SenderID != fcm.ID {
		t.Fatalf("fcm msg sender_id=%v want %s body=%s", fcmMsg.SenderID, fcm.ID, rec.Body)
	}
	// Mismatched client sender_id -> 400.
	rec = jsonRequest(t, r, "POST", "/v1/push/messages", key, map[string]any{
		"subscription_id": fcmSub.ID, "sender_id": apns.ID, "title": "x", "body": "y",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("mismatched sender: %d %s", rec.Code, rec.Body)
	}
	// Sender filter on messages list.
	rec = jsonRequest(t, r, "GET", "/v1/push/messages?sender_id="+fcm.ID, key, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), fcmMsg.ID) {
		t.Fatalf("sender filter: %d %s", rec.Code, rec.Body)
	}

	// Sender delete refused while a subscription is bound.
	rec = jsonRequest(t, r, "DELETE", "/v1/push/senders/"+fcm.ID, key, nil, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete bound sender: %d %s", rec.Code, rec.Body)
	}

	// Disabled sender refuses new subscriptions and sends.
	rec = jsonRequest(t, r, "PATCH", "/v1/push/senders/"+apns.ID, key, map[string]any{"enabled": false}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable apns: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/push/subscriptions", key, map[string]any{
		"endpoint": "apns-device-token-1", "sender_id": apns.ID,
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("disabled sender subscription: %d %s", rec.Code, rec.Body)
	}
}

func TestPushSenderScopes(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	_, _, readKey, err := d.Store.CreateProject(ctx, "reader", "Reader", []apikey.Scope{apikey.PushRead})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	rec := jsonRequest(t, r, "GET", "/v1/push/senders", readKey, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("read senders: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/push/senders", readKey, map[string]any{
		"name": "X", "kind": "fcm",
	}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("create sender with read key: %d %s want 403", rec.Code, rec.Body)
	}
}

func TestPushSenderSSRFBlocked(t *testing.T) {
	d := deps(testdb.New(t)) // default guard: blocks private/loopback/metadata/userinfo
	key := projectAndKey(t, d)
	r := New(d)
	rsaPEM := pushRSAKeyPEM(t)

	for _, bad := range []string{"http://127.0.0.1:8080", "http://169.254.169.254/latest/meta-data", "http://user:pass@8.8.8.8"} {
		rec := jsonRequest(t, r, "POST", "/v1/push/senders", key, map[string]any{
			"name": "bad-ntfy", "kind": "ntfy", "config": map[string]any{"server_url": bad},
		}, nil)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "egress policy") {
			t.Fatalf("ntfy %s: got %d %s, want 400 egress policy", bad, rec.Code, rec.Body)
		}
		rec = jsonRequest(t, r, "POST", "/v1/push/senders", key, map[string]any{
			"name": "bad-gotify", "kind": "gotify", "config": map[string]any{"server_url": bad},
			"credentials": map[string]any{"token": "tok"},
		}, nil)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "egress policy") {
			t.Fatalf("gotify %s: got %d %s, want 400 egress policy", bad, rec.Code, rec.Body)
		}
		rec = jsonRequest(t, r, "POST", "/v1/push/senders", key, map[string]any{
			"name": "bad-fcm", "kind": "fcm", "config": map[string]any{"project_id": "proj"},
			"credentials": map[string]any{"client_email": "svc@example.com", "private_key": rsaPEM, "token_uri": bad},
		}, nil)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "egress policy") {
			t.Fatalf("fcm token_uri %s: got %d %s, want 400 egress policy", bad, rec.Code, rec.Body)
		}
	}
}
