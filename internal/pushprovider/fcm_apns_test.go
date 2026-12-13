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
