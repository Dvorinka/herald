package pushprovider

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func rsaPEM(t *testing.T) (string, *rsa.PublicKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), &key.PublicKey
}

func ecPEM(t *testing.T) (string, *ecdsa.PublicKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})), &key.PublicKey
}

func decodeJWT(t *testing.T, token string) (header, claims map[string]any, sig []byte, signingInput string) {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt parts=%d", len(parts))
	}
	hb, _ := base64.RawURLEncoding.DecodeString(parts[0])
	cb, _ := base64.RawURLEncoding.DecodeString(parts[1])
	sig, _ = base64.RawURLEncoding.DecodeString(parts[2])
	if err := json.Unmarshal(hb, &header); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(cb, &claims); err != nil {
		t.Fatal(err)
	}
	return header, claims, sig, parts[0] + "." + parts[1]
}

func TestFCMTokenExchangeAndSend(t *testing.T) {
	privPEM, pub := rsaPEM(t)
	var tokenCalls atomic.Int32
	var sendStatus atomic.Int32
	sendStatus.Store(200)
	var lastAuth string
	var lastPayload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			tokenCalls.Add(1)
			body, _ := io.ReadAll(r.Body)
			vals, _ := parseForm(string(body))
			assertion := vals["assertion"]
			header, claims, sig, input := decodeJWT(t, assertion)
			if header["alg"] != "RS256" {
				t.Errorf("header alg=%v", header["alg"])
			}
			if claims["iss"] != "svc@proj.iam.gserviceaccount.com" || claims["scope"] != "https://www.googleapis.com/auth/firebase.messaging" {
				t.Errorf("claims=%v", claims)
			}
			sum := sha256.Sum256([]byte(input))
			if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig); err != nil {
				t.Errorf("rsa verify: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"ya29.mock","expires_in":3600}`))
		case "/send":
			lastAuth = r.Header.Get("Authorization")
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &lastPayload)
			code := int(sendStatus.Load())
			w.WriteHeader(code)
			if code == 200 {
				_, _ = w.Write([]byte(`{"name":"projects/proj/messages/abc"}`))
			} else if strings.Contains(string(body), "unregistered-token") {
				_, _ = w.Write([]byte(`{"error":{"code":404,"status":"UNREGISTERED","message":"Requested entity was not found."}}`))
			} else {
				_, _ = w.Write([]byte(`{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"bad payload"}}`))
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	s, err := NewFCMSender(FCMConfig{
		ProjectID: "proj", Email: "svc@proj.iam.gserviceaccount.com", PrivateKeyPEM: privPEM,
		TokenURI: srv.URL + "/token", SendURL: srv.URL + "/send",
	}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.Send(context.Background(), FCMMessage{Token: "tok1", Title: "Hi", Body: "There", URL: "/inbox", MessageID: "push_1"})
	if err != nil {
		t.Fatal(err)
	}
	if id != "projects/proj/messages/abc" {
		t.Fatalf("id=%q", id)
	}
	if lastAuth != "Bearer ya29.mock" {
		t.Fatalf("auth=%q", lastAuth)
	}
	msg, _ := lastPayload["message"].(map[string]any)
	nov, _ := msg["notification"].(map[string]any)
	if nov["title"] != "Hi" || nov["body"] != "There" || msg["token"] != "tok1" {
		t.Fatalf("payload=%v", lastPayload)
	}
	data, _ := msg["data"].(map[string]any)
	if data["herald_message_id"] != "push_1" || data["url"] != "/inbox" {
		t.Fatalf("data=%v", data)
	}
	// Second send reuses the cached token.
	if _, err := s.Send(context.Background(), FCMMessage{Token: "tok1", Title: "Hi", Body: "Two"}); err != nil {
		t.Fatal(err)
	}
	if tokenCalls.Load() != 1 {
		t.Fatalf("token calls=%d want 1 (cached)", tokenCalls.Load())
	}
	// UNREGISTERED -> gone.
	sendStatus.Store(404)
	if _, err := s.Send(context.Background(), FCMMessage{Token: "unregistered-token", Title: "x", Body: "y"}); !IsGone(err) {
		t.Fatalf("unregistered err=%v want gone", err)
	}
	sendStatus.Store(500)
	if _, err := s.Send(context.Background(), FCMMessage{Token: "tok1", Title: "x", Body: "y"}); !IsTransient(err) {
		t.Fatalf("500 err=%v want transient", err)
	}
	sendStatus.Store(400)
	if _, err := s.Send(context.Background(), FCMMessage{Token: "tok1", Title: "x", Body: "y"}); !IsPermanent(err) {
		t.Fatalf("400 err=%v want permanent", err)
	}
}

func parseForm(body string) (map[string]string, error) {
	out := map[string]string{}
	for _, pair := range strings.Split(body, "&") {
		k, v, _ := strings.Cut(pair, "=")
		out[k] = v
	}
	return out, nil
}

func TestAPNSSignAndSend(t *testing.T) {
	privPEM, pub := ecPEM(t)
	var status atomic.Int32
	status.Store(200)
	var lastTopic, lastType string
	var lastAuth string
	var sawPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastTopic = r.Header.Get("apns-topic")
		lastType = r.Header.Get("apns-push-type")
		lastAuth = r.Header.Get("Authorization")
		sawPath = r.URL.Path
		code := int(status.Load())
		if code == 200 {
			w.Header().Set("apns-id", "apns-id-123")
			w.WriteHeader(200)
			return
		}
		w.WriteHeader(code)
		if code == 400 {
			_, _ = w.Write([]byte(`{"reason":"BadDeviceToken"}`))
		}
	}))
	defer srv.Close()

	s, err := NewAPNSSender(APNSConfig{
		TeamID: "TEAM123", KeyID: "KEY123", BundleID: "com.example.app",
		PrivateKeyPEM: privPEM, BaseURL: srv.URL,
	}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	// Local probe signs without network.
	if err := s.TestConnection(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
	id, err := s.Send(context.Background(), APNSMessage{Token: "devtoken", Title: "Hi", Body: "There", MessageID: "push_9"})
	if err != nil {
		t.Fatal(err)
	}
	if id != "apns-id-123" {
		t.Fatalf("id=%q", id)
	}
	if lastTopic != "com.example.app" || lastType != "alert" {
		t.Fatalf("topic=%q type=%q", lastTopic, lastType)
	}
	if sawPath != "/3/device/devtoken" {
		t.Fatalf("path=%q", sawPath)
	}
	token := strings.TrimPrefix(lastAuth, "Bearer ")
	header, claims, sig, input := decodeJWT(t, token)
	if header["kid"] != "KEY123" || header["alg"] != "ES256" || claims["iss"] != "TEAM123" {
		t.Fatalf("jwt header=%v claims=%v", header, claims)
	}
	sum := sha256.Sum256([]byte(input))
	rI := new(big.Int).SetBytes(sig[:32])
	sI := new(big.Int).SetBytes(sig[32:])
	if !ecdsa.Verify(pub, sum[:], rI, sI) {
		t.Fatal("APNs JWT signature does not verify")
	}
	status.Store(410)
	if _, err := s.Send(context.Background(), APNSMessage{Token: "devtoken", Title: "x", Body: "y"}); !IsGone(err) {
		t.Fatalf("410 err=%v want gone", err)
	}
	status.Store(400)
	if _, err := s.Send(context.Background(), APNSMessage{Token: "devtoken", Title: "x", Body: "y"}); !IsGone(err) {
		t.Fatalf("BadDeviceToken err=%v want gone", err)
	}
	status.Store(503)
	if _, err := s.Send(context.Background(), APNSMessage{Token: "devtoken", Title: "x", Body: "y"}); !IsTransient(err) {
		t.Fatalf("503 err=%v want transient", err)
	}
}

func TestFCMRichHints(t *testing.T) {
	privPEM, _ := rsaPEM(t)
	var lastPayload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"ya29.x","expires_in":3600}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &lastPayload)
		_, _ = w.Write([]byte(`{"name":"projects/p/messages/m1"}`))
	}))
	defer srv.Close()
	s, err := NewFCMSender(FCMConfig{ProjectID: "p", Email: "svc@p.iam.gserviceaccount.com", PrivateKeyPEM: privPEM, TokenURI: srv.URL + "/token", SendURL: srv.URL + "/send"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Send(context.Background(), FCMMessage{Token: "tok", Title: "T", Body: "B", TTLSeconds: 120, Urgency: "low", Icon: "https://x/i.png", Data: map[string]string{"deep": "link"}, Silent: true, MutableContent: true, Topic: "news"})
	if err != nil {
		t.Fatal(err)
	}
	msg, _ := lastPayload["message"].(map[string]any)
	// Token is the sole target; Topic is a collapse hint only.
	if _, ok := msg["topic"]; ok {
		t.Fatalf("top-level topic must never be emitted alongside token: %v", msg)
	}
	if msg["token"] != "tok" {
		t.Fatalf("token=%v", msg["token"])
	}
	notification, _ := msg["notification"].(map[string]any)
	if _, ok := notification["icon"]; ok {
		t.Fatalf("generic notification must not carry icon: %v", notification)
	}
	android, _ := msg["android"].(map[string]any)
	if android["ttl"] != "120s" || android["priority"] != "NORMAL" {
		t.Fatalf("android=%v", android)
	}
	if android["collapse_key"] != "news" {
		t.Fatalf("android collapse_key=%v want news", android["collapse_key"])
	}
	androidNotif, _ := android["notification"].(map[string]any)
	if androidNotif["icon"] != "https://x/i.png" {
		t.Fatalf("android notification=%v", androidNotif)
	}
	data, _ := msg["data"].(map[string]any)
	if data["deep"] != "link" {
		t.Fatalf("data=%v", data)
	}
	apns, _ := msg["apns"].(map[string]any)
	aps, _ := apns["payload"].(map[string]any)
	apsMap, _ := aps["aps"].(map[string]any)
	if apsMap["content-available"] != float64(1) || apsMap["mutable-content"] != float64(1) {
		t.Fatalf("aps=%v", apsMap)
	}
	apnsHeaders, _ := apns["headers"].(map[string]any)
	if apnsHeaders["apns-collapse-id"] != "news" {
		t.Fatalf("apns headers=%v", apnsHeaders)
	}
	webpush, _ := msg["webpush"].(map[string]any)
	webpushHeaders, _ := webpush["headers"].(map[string]any)
	if webpushHeaders["Topic"] != "news" {
		t.Fatalf("webpush headers=%v", webpushHeaders)
	}
	webpushNotif, _ := webpush["notification"].(map[string]any)
	if webpushNotif["icon"] != "https://x/i.png" {
		t.Fatalf("webpush notification=%v", webpushNotif)
	}
}

func TestAPNSRichHints(t *testing.T) {
	privPEM, _ := ecPEM(t)
	var lastExp, lastCollapse, lastPrio string
	var lastPayload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastExp = r.Header.Get("apns-expiration")
		lastCollapse = r.Header.Get("apns-collapse-id")
		lastPrio = r.Header.Get("apns-priority")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &lastPayload)
		w.Header().Set("apns-id", "apns-1")
	}))
	defer srv.Close()
	s, err := NewAPNSSender(APNSConfig{TeamID: "T", KeyID: "K", BundleID: "com.x.app", PrivateKeyPEM: privPEM, BaseURL: srv.URL}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Send(context.Background(), APNSMessage{Token: "dev", Title: "T", Body: "B", TTLSeconds: 60, Urgency: "low", Topic: "collapse-1", Badge: "3", MutableContent: true, Silent: true, Data: map[string]string{"link": "/inbox"}})
	if err != nil {
		t.Fatal(err)
	}
	if lastExp == "" || lastCollapse != "collapse-1" || lastPrio != "5" {
		t.Fatalf("exp=%q collapse=%q prio=%q", lastExp, lastCollapse, lastPrio)
	}
	aps, _ := lastPayload["aps"].(map[string]any)
	if aps["badge"] != float64(3) || aps["mutable-content"] != float64(1) || aps["content-available"] != float64(1) {
		t.Fatalf("aps=%v", aps)
	}
	if lastPayload["link"] != "/inbox" {
		t.Fatalf("custom data missing: %v", lastPayload)
	}
}

func TestWebPushSendMessageHints(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	privBytes := make([]byte, 32)
	privBytesBig := priv.D.Bytes()
	copy(privBytes[32-len(privBytesBig):], privBytesBig)
	pubPoint := elliptic.Marshal(elliptic.P256(), priv.X, priv.Y)
	cfg := Config{
		PublicKey:  base64.RawURLEncoding.EncodeToString(pubPoint),
		PrivateKey: base64.RawURLEncoding.EncodeToString(privBytes),
		Subject:    "mailto:test@example.com",
	}
	var hdrs http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdrs = r.Header
		w.Header().Set("Location", "https://push.example.com/sub/1")
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	ua, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sub := Subscription{Endpoint: srv.URL + "/push", P256DH: elliptic.Marshal(elliptic.P256(), ua.X, ua.Y), Auth: make([]byte, 16)}
	s, err := NewWebPushSender(cfg, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SendMessage(context.Background(), sub, Message{Title: "Hi", Body: "there", TTLSeconds: 300, Urgency: "low", Topic: "t1", Icon: "https://x/i.png", Silent: true}); err != nil {
		t.Fatal(err)
	}
	if hdrs.Get("TTL") != "300" || hdrs.Get("Urgency") != "low" || hdrs.Get("Topic") != "t1" {
		t.Fatalf("headers TTL=%q Urgency=%q Topic=%q", hdrs.Get("TTL"), hdrs.Get("Urgency"), hdrs.Get("Topic"))
	}
	// Zero hints keep historic defaults.
	if _, err := s.Send(context.Background(), sub, []byte(`{"title":"x"}`)); err != nil {
		t.Fatal(err)
	}
	if hdrs.Get("TTL") != "86400" || hdrs.Get("Urgency") != "high" || hdrs.Get("Topic") != "" {
		t.Fatalf("defaults TTL=%q Urgency=%q Topic=%q", hdrs.Get("TTL"), hdrs.Get("Urgency"), hdrs.Get("Topic"))
	}
}

func TestWebPushTopicNormalization(t *testing.T) {
	// Valid short base64url topics pass through unchanged.
	for _, topic := range []string{"news", "News-2026_x", strings.Repeat("a", 32)} {
		if got := webPushTopic(topic); got != topic {
			t.Fatalf("webPushTopic(%q)=%q want unchanged", topic, got)
		}
	}
	// Overlong or non-base64url topics become the exact 32-char
	// base64url token from sha256(topic)[:24].
	for _, topic := range []string{strings.Repeat("a", 33), "news/today:2026!", "has space and symbols+"} {
		sum := sha256.Sum256([]byte(topic))
		want := base64.RawURLEncoding.EncodeToString(sum[:24])
		got := webPushTopic(topic)
		if got != want || len(got) != 32 {
			t.Fatalf("webPushTopic(%q)=%q want %q (32 chars)", topic, got, want)
		}
	}
}

func TestFCMWebPushTopicNormalizedOnlyWebpushHeader(t *testing.T) {
	privPEM, _ := rsaPEM(t)
	var lastPayload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"ya29.x","expires_in":3600}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &lastPayload)
		_, _ = w.Write([]byte(`{"name":"projects/p/messages/m1"}`))
	}))
	defer srv.Close()
	s, err := NewFCMSender(FCMConfig{ProjectID: "p", Email: "svc@p.iam.gserviceaccount.com", PrivateKeyPEM: privPEM, TokenURI: srv.URL + "/token", SendURL: srv.URL + "/send"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	longTopic := "news/today:2026!with-symbols-and-more-than-thirty-two-chars"
	if _, err := s.Send(context.Background(), FCMMessage{Token: "tok", Title: "T", Body: "B", Topic: longTopic}); err != nil {
		t.Fatal(err)
	}
	msg, _ := lastPayload["message"].(map[string]any)
	// Raw topic still drives Android/APNs collapse hints.
	android, _ := msg["android"].(map[string]any)
	if android["collapse_key"] != longTopic {
		t.Fatalf("android collapse_key=%v want raw topic", android["collapse_key"])
	}
	apns, _ := msg["apns"].(map[string]any)
	apnsHeaders, _ := apns["headers"].(map[string]any)
	if apnsHeaders["apns-collapse-id"] != longTopic {
		t.Fatalf("apns-collapse-id=%v want raw topic", apnsHeaders["apns-collapse-id"])
	}
	// Only the Web Push Topic header is normalised.
	webpush, _ := msg["webpush"].(map[string]any)
	webpushHeaders, _ := webpush["headers"].(map[string]any)
	gotTopic, _ := webpushHeaders["Topic"].(string)
	if len(gotTopic) != 32 || gotTopic == longTopic {
		t.Fatalf("webpush Topic=%q want normalised 32-char token", gotTopic)
	}
	sum := sha256.Sum256([]byte(longTopic))
	if want := base64.RawURLEncoding.EncodeToString(sum[:24]); gotTopic != want {
		t.Fatalf("webpush Topic=%q want %q", gotTopic, want)
	}
	// A short valid topic is left alone end-to-end (covered with
	// "news" in TestFCMRichHints).
}
