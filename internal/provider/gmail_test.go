package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGmailSendRaw(t *testing.T) {
	var path, auth string
	var payload map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &payload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"gmail-msg-1","threadId":"t1"}`)
	}))
	defer srv.Close()
	p, err := NewGmail(GmailConfig{AccessToken: "tok", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	msg := postmarkTestMessage(t)
	id, err := p.Send(context.Background(), msg)
	if err != nil {
		t.Fatal(err)
	}
	if id != "gmail-msg-1" || path != "/gmail/v1/users/me/messages/send" || auth != "Bearer tok" {
		t.Fatalf("id=%q path=%q auth=%q", id, path, auth)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(payload["raw"])
	if err != nil || string(decoded) != string(msg.Raw) {
		t.Fatalf("raw field not base64url MIME: %v", err)
	}
}

func TestGmailClassificationAndTokenSource(t *testing.T) {
	for _, tc := range []struct {
		status    int
		transient bool
	}{
		{429, true}, {503, true}, {400, false}, {401, false}, {422, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, `{"error":{"message":"boom"}}`)
		}))
		p, err := NewGmail(GmailConfig{BaseURL: srv.URL, TokenSource: func(context.Context) (string, error) { return "t", nil }})
		if err != nil {
			t.Fatal(err)
		}
		_, err = p.Send(context.Background(), postmarkTestMessage(t))
		srv.Close()
		if err == nil || IsTransient(err) != tc.transient {
			t.Fatalf("status %d err=%v transient=%v", tc.status, err, tc.transient)
		}
	}
	if _, err := NewGmail(GmailConfig{}); err == nil {
		t.Fatal("missing token accepted")
	}
}
