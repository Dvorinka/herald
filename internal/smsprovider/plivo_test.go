package smsprovider

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPlivoSend(t *testing.T) {
	var path, user, pass string
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		var ok bool
		user, pass, ok = r.BasicAuth()
		if !ok {
			t.Error("missing basic auth")
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &payload)
		_, _ = io.WriteString(w, `{"message_uuid":["uuid-1"],"message":"message(s) queued"}`)
	}))
	defer srv.Close()
	p, err := NewPlivo(PlivoConfig{AuthID: "MA123", AuthToken: "tok", BaseURL: srv.URL, From: "+15551230000"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Send(context.Background(), Message{To: "+15559876543", Body: "hi", MediaURLs: []string{"https://x/a.jpg"}})
	if err != nil {
		t.Fatal(err)
	}
	if id != "uuid-1" || path != "/v1/Account/MA123/Message/" || user != "MA123" || pass != "tok" {
		t.Fatalf("id=%q path=%q user=%q", id, path, user)
	}
	if payload["src"] != "+15551230000" || payload["dst"] != "+15559876543" || payload["text"] != "hi" || payload["type"] != "mms" {
		t.Fatalf("payload=%v", payload)
	}
}

func TestPlivoClassification(t *testing.T) {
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
		p, err := NewPlivo(PlivoConfig{AuthID: "MA", AuthToken: "t", BaseURL: srv.URL, From: "+1"})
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

func TestVerifyPlivoV3Signature(t *testing.T) {
	token, method, fullURL, nonce := "auth-token", "POST", "https://app.example.com/hooks/plivo", "nonce-42"
	body := []byte(`{"event":"delivered"}`)
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte(method + fullURL + nonce))
	mac.Write(body)
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if !VerifyPlivoV3Signature(token, method, fullURL, nonce, body, sig) {
		t.Fatal("valid signature rejected")
	}
	if VerifyPlivoV3Signature(token, method, fullURL, nonce, []byte("tampered"), sig) {
		t.Fatal("tampered body accepted")
	}
	if VerifyPlivoV3Signature("wrong", method, fullURL, nonce, body, sig) {
		t.Fatal("wrong token accepted")
	}
	if VerifyPlivoV3Signature(token, method, fullURL, nonce, body, "") {
		t.Fatal("empty signature accepted")
	}
}
