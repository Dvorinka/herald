package api

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/pushprovider"
	"github.com/Dvorinka/herald/internal/pushworker"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/testdb"
	"golang.org/x/crypto/hkdf"
)

type pushSubResp struct {
	ID       string `json:"id"`
	Endpoint string `json:"endpoint"`
	Status   string `json:"status"`
}
type pushMsgResp struct {
	ID                string  `json:"id"`
	SubscriptionID    *string `json:"subscription_id"`
	Title             string  `json:"title"`
	Status            string  `json:"status"`
	Attempts          int     `json:"attempts"`
	ProviderMessageID string  `json:"provider_message_id"`
}

func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

type pushFixture struct {
	vapidPubB64, vapidPrivB64 string
	vapidPub                  *ecdsa.PublicKey
	subPriv                   *ecdh.PrivateKey
	subP256DH, subAuthB64     string
	authSecret                []byte
}

func newPushFixture(t *testing.T) pushFixture {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	priv32 := make([]byte, 32)
	priv.D.FillBytes(priv32)
	subPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	if _, err := rand.Read(auth); err != nil {
		t.Fatal(err)
	}
	return pushFixture{
		vapidPubB64:  b64url(elliptic.Marshal(priv.Curve, priv.PublicKey.X, priv.PublicKey.Y)),
		vapidPrivB64: b64url(priv32),
		vapidPub:     &priv.PublicKey,
		subPriv:      subPriv,
		subP256DH:    b64url(subPriv.PublicKey().Bytes()),
		subAuthB64:   b64url(auth),
		authSecret:   auth,
	}
}

func (f pushFixture) deps(t *testing.T) Deps {
	d := deps(testdb.New(t))
	d.VAPID = pushprovider.Config{PublicKey: f.vapidPubB64, PrivateKey: f.vapidPrivB64, Subject: "mailto:push@example.com"}
	return d
}

func (f pushFixture) subscribe(t *testing.T, r http.Handler, key, endpoint string) pushSubResp {
	t.Helper()
	rec := jsonRequest(t, r, "POST", "/v1/push/subscriptions", key, map[string]any{
		"endpoint":   endpoint,
		"keys":       map[string]any{"p256dh": f.subP256DH, "auth": f.subAuthB64},
		"user_agent": "test-browser",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("subscribe: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), f.subAuthB64) || strings.Contains(rec.Body.String(), f.subP256DH) {
		t.Fatalf("subscription response leaks keys: %s", rec.Body)
	}
	var out pushSubResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// decryptPushPayload mirrors RFC 8291 aes128gcm decryption with the
// subscriber's own keys: proves the sender's encryption is correct.
func (f pushFixture) decryptPushPayload(t *testing.T, body []byte) []byte {
	t.Helper()
	if len(body) < 16+4+1+65 {
		t.Fatalf("ciphertext too short: %d", len(body))
	}
	salt := body[:16]
	idlen := int(body[20])
	asPubBytes := body[21 : 21+idlen]
	asPub, err := ecdh.P256().NewPublicKey(asPubBytes)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := f.subPriv.ECDH(asPub)
	if err != nil {
		t.Fatal(err)
	}
	uaPub := f.subPriv.PublicKey().Bytes()
	info := append([]byte("WebPushInfo\x00"), uaPub...)
	info = append(info, asPubBytes...)
	derive := func(secret, saltB, infoB []byte, n int) []byte {
		r := hkdf.New(sha256.New, secret, saltB, infoB)
		out := make([]byte, n)
		if _, err := io.ReadFull(r, out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	ikm := derive(shared, f.authSecret, info, 32)
	cek := derive(ikm, salt, []byte("Content-Encoding: aes128gcm\x00"), 16)
	nonce := derive(ikm, salt, []byte("Content-Encoding: nonce\x00"), 12)
	block, err := aes.NewCipher(cek)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := gcm.Open(nil, nonce, body[21+idlen:], nil)
	if err != nil {
		t.Fatalf("decrypt payload: %v", err)
	}
	if len(plain) == 0 || plain[len(plain)-1] != 0x02 {
		t.Fatalf("missing final-record delimiter: %v", plain)
	}
	return plain[:len(plain)-1]
}

func (f pushFixture) verifyVapid(t *testing.T, authHeader string) {
	t.Helper()
	if !strings.HasPrefix(authHeader, "vapid t=") || !strings.Contains(authHeader, ", k="+f.vapidPubB64) {
		t.Fatalf("bad Authorization header: %q", authHeader)
	}
	token := strings.TrimPrefix(strings.SplitN(authHeader, ",", 2)[0], "vapid t=")
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("bad JWT: %q", token)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != 64 {
		t.Fatalf("bad JWT signature encoding: %v len=%d", err, len(sig))
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r := new(big.Int).SetBytes(sig[:32])
	s := new(big.Int).SetBytes(sig[32:])
	if !ecdsa.Verify(f.vapidPub, sum[:], r, s) {
		t.Fatal("VAPID JWT signature does not verify")
	}
	claimsB, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var claims map[string]any
	if err := json.Unmarshal(claimsB, &claims); err != nil {
		t.Fatal(err)
	}
	if claims["sub"] != "mailto:push@example.com" {
		t.Fatalf("claims: %v", claims)
	}
	_ = binary.BigEndian
}

type fakePushService struct {
	mu       sync.Mutex
	status   atomicStatus
	lastBody []byte
	lastAuth string
	lastTTL  string
	server   *httptest.Server
}
type atomicStatus struct {
	mu sync.Mutex
	v  int
}

func (a *atomicStatus) get() int  { a.mu.Lock(); defer a.mu.Unlock(); return a.v }
func (a *atomicStatus) set(v int) { a.mu.Lock(); defer a.mu.Unlock(); a.v = v }

func newFakePushService(status int) *fakePushService {
	f := &fakePushService{}
	f.status.set(status)
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.lastBody = body
		f.lastAuth = r.Header.Get("Authorization")
		f.lastTTL = r.Header.Get("TTL")
		f.mu.Unlock()
		code := f.status.get()
		if code >= 200 && code < 300 {
			w.Header().Set("Location", "https://push.example/messages/abc")
		}
		w.WriteHeader(code)
	}))
	return f
}
func (f *fakePushService) Close() { f.server.Close() }
func (f *fakePushService) captured() ([]byte, string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastBody, f.lastAuth, f.lastTTL
}

func TestPushSendWorkerDeliversEncrypted(t *testing.T) {
	ctx := context.Background()
	fx := newPushFixture(t)
	d := fx.deps(t)
	key := projectAndKey(t, d)
	r := New(d)
	svc := newFakePushService(201)
	defer svc.Close()

	sub := fx.subscribe(t, r, key, svc.server.URL+"/push/1")
	// Upsert: same endpoint refreshes, same id, 200 (not a second row).
	rec := jsonRequest(t, r, "POST", "/v1/push/subscriptions", key, map[string]any{
		"endpoint": svc.server.URL + "/push/1",
		"keys":     map[string]any{"p256dh": fx.subP256DH, "auth": fx.subAuthB64},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("re-subscribe: %d %s", rec.Code, rec.Body)
	}
	var again pushSubResp
	_ = json.Unmarshal(rec.Body.Bytes(), &again)
	if again.ID != sub.ID {
		t.Fatalf("upsert ids %s vs %s", again.ID, sub.ID)
	}
	// VAPID public key endpoint.
	rec = jsonRequest(t, r, "GET", "/v1/push/vapid-public-key", key, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), fx.vapidPubB64) {
		t.Fatalf("vapid key: %d %s", rec.Code, rec.Body)
	}

	rec = jsonRequest(t, r, "POST", "/v1/push/messages", key, map[string]any{
		"subscription_id": sub.ID, "title": "Hello", "body": "World", "url": "/inbox",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("send push: %d %s", rec.Code, rec.Body)
	}
	var msg pushMsgResp
	_ = json.Unmarshal(rec.Body.Bytes(), &msg)
	if msg.Status != "queued" {
		t.Fatalf("queued: %+v", msg)
	}

	w := pushworker.New(d.Store, d.SecretKey, d.VAPID, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/push/messages/"+msg.ID, key, nil, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &msg)
	if msg.Status != "sent" || msg.ProviderMessageID != "https://push.example/messages/abc" {
		t.Fatalf("after worker: %+v", msg)
	}
	body, auth, ttl := svc.captured()
	if ttl != "86400" {
		t.Fatalf("TTL=%q want 86400", ttl)
	}
	fx.verifyVapid(t, auth)
	plain := fx.decryptPushPayload(t, body)
	var payload struct {
		Title string `json:"title"`
		Body  string `json:"body"`
		URL   string `json:"url"`
	}
	if err := json.Unmarshal(plain, &payload); err != nil {
		t.Fatalf("payload json %q: %v", plain, err)
	}
	if payload.Title != "Hello" || payload.Body != "World" || payload.URL != "/inbox" {
		t.Fatalf("payload: %+v", payload)
	}
	// Cancel after sent must conflict.
	rec = jsonRequest(t, r, "POST", "/v1/push/messages/"+msg.ID+"/cancel", key, nil, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("cancel sent: %d %s", rec.Code, rec.Body)
	}
}

func TestPushGoneMarksSubscription(t *testing.T) {
	ctx := context.Background()
	fx := newPushFixture(t)
	d := fx.deps(t)
	key := projectAndKey(t, d)
	r := New(d)
	svc := newFakePushService(410)
	defer svc.Close()
	sub := fx.subscribe(t, r, key, svc.server.URL+"/push/gone")

	rec := jsonRequest(t, r, "POST", "/v1/push/messages", key, map[string]any{
		"subscription_id": sub.ID, "title": "T", "body": "B",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("send: %d %s", rec.Code, rec.Body)
	}
	var msg pushMsgResp
	_ = json.Unmarshal(rec.Body.Bytes(), &msg)

	w := pushworker.New(d.Store, d.SecretKey, d.VAPID, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/push/messages/"+msg.ID, key, nil, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &msg)
	if msg.Status != "failed" {
		t.Fatalf("gone message: %+v", msg)
	}
	rec = jsonRequest(t, r, "GET", "/v1/push/subscriptions/"+sub.ID, key, nil, nil)
	var after pushSubResp
	_ = json.Unmarshal(rec.Body.Bytes(), &after)
	if after.Status != "gone" {
		t.Fatalf("subscription after 410: %+v", after)
	}
	// New sends to a gone subscription are refused at queue time.
	rec = jsonRequest(t, r, "POST", "/v1/push/messages", key, map[string]any{
		"subscription_id": sub.ID, "title": "T", "body": "B2",
	}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("send to gone: %d %s", rec.Code, rec.Body)
	}
	var goneEvents int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'push.subscription_gone'`, sub.ID).Scan(&goneEvents); err != nil {
		t.Fatal(err)
	}
	if goneEvents != 1 {
		t.Fatalf("push.subscription_gone events=%d want 1", goneEvents)
	}
}

func TestPushTransientRetryAndCancel(t *testing.T) {
	ctx := context.Background()
	fx := newPushFixture(t)
	d := fx.deps(t)
	key := projectAndKey(t, d)
	r := New(d)
	svc := newFakePushService(503)
	defer svc.Close()
	sub := fx.subscribe(t, r, key, svc.server.URL+"/push/retry")

	rec := jsonRequest(t, r, "POST", "/v1/push/messages", key, map[string]any{
		"subscription_id": sub.ID, "title": "T", "body": "B",
	}, nil)
	var msg pushMsgResp
	_ = json.Unmarshal(rec.Body.Bytes(), &msg)
	w := pushworker.New(d.Store, d.SecretKey, d.VAPID, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/push/messages/"+msg.ID, key, nil, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &msg)
	if msg.Status != "queued" || msg.Attempts != 1 {
		t.Fatalf("after 503: %+v want queued/1", msg)
	}
	// Backdate the retry, flip the service healthy, deliver.
	if _, err := d.DB.Exec(ctx, `UPDATE push_messages SET next_attempt_at = now() WHERE id = $1`, msg.ID); err != nil {
		t.Fatal(err)
	}
	svc.status.set(201)
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/push/messages/"+msg.ID, key, nil, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &msg)
	if msg.Status != "sent" || msg.Attempts != 2 {
		t.Fatalf("after retry success: %+v", msg)
	}

	// Cancel rules: queued ok, second cancel conflicts.
	rec = jsonRequest(t, r, "POST", "/v1/push/messages", key, map[string]any{
		"subscription_id": sub.ID, "title": "T2", "body": "B2",
	}, nil)
	var m2 pushMsgResp
	_ = json.Unmarshal(rec.Body.Bytes(), &m2)
	rec = jsonRequest(t, r, "POST", "/v1/push/messages/"+m2.ID+"/cancel", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel queued: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/push/messages/"+m2.ID+"/cancel", key, nil, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("second cancel: %d %s", rec.Code, rec.Body)
	}
	// Delete in use: queue another, delete must refuse.
	rec = jsonRequest(t, r, "POST", "/v1/push/messages", key, map[string]any{
		"subscription_id": sub.ID, "title": "T3", "body": "B3",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("queue third: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "DELETE", "/v1/push/subscriptions/"+sub.ID, key, nil, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete in use: %d %s", rec.Code, rec.Body)
	}
	_ = secret.Key{}
}

func TestPushUnconfiguredAndScopes(t *testing.T) {
	ctx := context.Background()
	fx := newPushFixture(t)
	// No VAPID in Deps: key endpoint 404, send 400, subscribe still works.
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	svc := newFakePushService(201)
	defer svc.Close()
	sub := fx.subscribe(t, r, key, svc.server.URL+"/push/x")
	rec := jsonRequest(t, r, "GET", "/v1/push/vapid-public-key", key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("vapid unconfigured: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/push/messages", key, map[string]any{
		"subscription_id": sub.ID, "title": "T", "body": "B",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("send unconfigured: %d %s", rec.Code, rec.Body)
	}

	// Scope matrix on a VAPID-configured instance.
	d2 := fx.deps(t)
	r2 := New(d2)
	proj, _, readKey, err := d2.Store.CreateProject(ctx, "reader", "Reader", []apikey.Scope{apikey.PushRead})
	if err != nil {
		t.Fatal(err)
	}
	_ = proj
	rec = jsonRequest(t, r2, "GET", "/v1/push/vapid-public-key", readKey, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("push:read vapid key: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r2, "POST", "/v1/push/messages", readKey, map[string]any{
		"subscription_id": sub.ID, "title": "T", "body": "B",
	}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("push:read send: %d %s", rec.Code, rec.Body)
	}
	// Legacy bundles never imply push:*.
	for name, scopes := range map[string][]apikey.Scope{
		"send": {apikey.Send}, "read": {apikey.Read}, "inbound": {apikey.Inbound},
	} {
		_, _, legacyKey, err := d2.Store.CreateProject(ctx, "leg"+name, name, scopes)
		if err != nil {
			t.Fatal(err)
		}
		rec = jsonRequest(t, r2, "GET", "/v1/push/subscriptions", legacyKey, nil, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("legacy %s list subscriptions: %d %s", name, rec.Code, rec.Body)
		}
		rec = jsonRequest(t, r2, "GET", "/v1/push/vapid-public-key", legacyKey, nil, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("legacy %s vapid key: %d %s", name, rec.Code, rec.Body)
		}
	}
	if apikey.Allows([]string{"read"}, apikey.PushRead) || apikey.Allows([]string{"send"}, apikey.PushSend) || apikey.Allows([]string{"admin"}, apikey.PushWrite) == false {
		t.Fatal("Allows legacy push implication wrong (admin must pass, read/send must not)")
	}
}

func TestPushIdempotency(t *testing.T) {
	fx := newPushFixture(t)
	d := fx.deps(t)
	key := projectAndKey(t, d)
	r := New(d)
	svc := newFakePushService(201)
	defer svc.Close()
	sub := fx.subscribe(t, r, key, svc.server.URL+"/push/idem")
	payload := map[string]any{"subscription_id": sub.ID, "title": "T", "body": "B"}
	hdr := map[string]string{"Idempotency-Key": "p-1"}
	first := jsonRequest(t, r, "POST", "/v1/push/messages", key, payload, hdr)
	if first.Code != http.StatusCreated {
		t.Fatalf("first: %d %s", first.Code, first.Body)
	}
	var a pushMsgResp
	_ = json.Unmarshal(first.Body.Bytes(), &a)
	second := jsonRequest(t, r, "POST", "/v1/push/messages", key, payload, hdr)
	if second.Code != http.StatusOK {
		t.Fatalf("replay: %d %s", second.Code, second.Body)
	}
	var b pushMsgResp
	_ = json.Unmarshal(second.Body.Bytes(), &b)
	if a.ID != b.ID {
		t.Fatalf("replay ids %s vs %s", a.ID, b.ID)
	}
	conflict := jsonRequest(t, r, "POST", "/v1/push/messages", key, map[string]any{
		"subscription_id": sub.ID, "title": "T", "body": "CHANGED",
	}, hdr)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("conflict: %d %s", conflict.Code, conflict.Body)
	}
}
