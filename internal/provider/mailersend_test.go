package provider

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMailerSendSend(t *testing.T) {
	var path, auth string
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &payload)
		w.Header().Set("X-Message-Id", "ms-123")
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	p, err := NewMailerSend(MailerSendConfig{APIKey: "mls-key", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Send(context.Background(), postmarkTestMessage(t))
	if err != nil {
		t.Fatal(err)
	}
	if id != "ms-123" || path != "/v1/email" || auth != "Bearer mls-key" {
		t.Fatalf("id=%q path=%q auth=%q", id, path, auth)
	}
	from, _ := payload["from"].(map[string]any)
	if from["email"] != "app@example.com" || payload["subject"] != "Welcome" {
		t.Fatalf("payload=%v", payload)
	}
}

func TestMailerSendClassification(t *testing.T) {
	for _, tc := range []struct {
		status    int
		transient bool
	}{
		{429, true}, {500, true}, {400, false}, {401, false}, {422, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, `{"message":"boom"}`)
		}))
		p, err := NewMailerSend(MailerSendConfig{APIKey: "k", BaseURL: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		_, err = p.Send(context.Background(), postmarkTestMessage(t))
		srv.Close()
		if err == nil || IsTransient(err) != tc.transient {
			t.Fatalf("status %d err=%v transient=%v", tc.status, err, tc.transient)
		}
	}
}

func TestVerifyMailerSendWebhook(t *testing.T) {
	body := []byte(`{"event":"delivered"}`)
	mac := hmac.New(sha256.New, []byte("whsec"))
	mac.Write(body)
	sig := hex.EncodeToString(mac.Sum(nil))
	if !VerifyMailerSendWebhook("whsec", body, sig) {
		t.Fatal("valid signature rejected")
	}
	if VerifyMailerSendWebhook("whsec", body, "deadbeef") {
		t.Fatal("invalid signature accepted")
	}
	if VerifyMailerSendWebhook("wrong", body, sig) {
		t.Fatal("wrong-secret signature accepted")
	}
	if VerifyMailerSendWebhook("", body, sig) {
		t.Fatal("empty secret accepted")
	}
}
