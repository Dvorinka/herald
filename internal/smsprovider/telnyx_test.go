package smsprovider

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestTelnyxSend(t *testing.T) {
	var path, auth string
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &payload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":{"id":"msg-1"}}`)
	}))
	defer srv.Close()
	p, err := NewTelnyx(TelnyxConfig{APIKey: "KEY123", BaseURL: srv.URL, From: "+15551230000"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Send(context.Background(), Message{To: "+15559876543", Body: "hi", MediaURLs: []string{"https://x/a.jpg"}})
	if err != nil {
		t.Fatal(err)
	}
	if id != "msg-1" || path != "/v2/messages" || auth != "Bearer KEY123" {
		t.Fatalf("id=%q path=%q auth=%q", id, path, auth)
	}
	if payload["from"] != "+15551230000" || payload["to"] != "+15559876543" || payload["text"] != "hi" {
		t.Fatalf("payload=%v", payload)
	}
	media, _ := payload["media_urls"].([]any)
	if len(media) != 1 {
		t.Fatalf("media_urls=%v", payload["media_urls"])
	}
}

func TestTelnyxClassification(t *testing.T) {
	for _, tc := range []struct {
		status    int
		transient bool
	}{
		{429, true}, {500, true}, {400, false}, {401, false}, {422, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, `{"errors":[{"detail":"boom"}]}`)
		}))
		p, err := NewTelnyx(TelnyxConfig{APIKey: "k", BaseURL: srv.URL, From: "+1"})
		if err != nil {
			t.Fatal(err)
		}
		_, err = p.Send(context.Background(), Message{To: "+2", Body: "x"})
		srv.Close()
		if err == nil || IsTransient(err) != tc.transient {
			t.Fatalf("status %d err=%v transient=%v", tc.status, err, tc.transient)
		}
	}
}

func TestVerifyTelnyxWebhook(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"data":{"id":"1"}}`)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	sig := ed25519.Sign(priv, []byte(ts+"|"+string(body)))
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	sigB64 := base64.StdEncoding.EncodeToString(sig)
	if err := VerifyTelnyxWebhook(pubB64, ts, sigB64, body, 5*time.Minute); err != nil {
		t.Fatalf("valid webhook rejected: %v", err)
	}
	if err := VerifyTelnyxWebhook(pubB64, ts, sigB64, []byte("tampered"), 5*time.Minute); err == nil {
		t.Fatal("tampered body accepted")
	}
	old := strconv.FormatInt(time.Now().Add(-time.Hour).Unix(), 10)
	oldSig := ed25519.Sign(priv, []byte(old+"|"+string(body)))
	if err := VerifyTelnyxWebhook(pubB64, old, base64.StdEncoding.EncodeToString(oldSig), body, 5*time.Minute); err == nil {
		t.Fatal("stale timestamp accepted")
	}
	fmt.Println("ok")
}
