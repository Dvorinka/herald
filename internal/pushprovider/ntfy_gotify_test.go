package pushprovider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestNtfySend(t *testing.T) {
	var path, auth, title, prio, icon, click string
	var body []byte
	var status atomic.Int32
	status.Store(200)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		auth = r.Header.Get("Authorization")
		title, prio, icon, click = r.Header.Get("Title"), r.Header.Get("Priority"), r.Header.Get("Icon"), r.Header.Get("Click")
		body, _ = io.ReadAll(r.Body)
		code := int(status.Load())
		w.WriteHeader(code)
		if code == 200 {
			_, _ = io.WriteString(w, `{"id":"ntfy-id-1"}`)
		} else {
			_, _ = io.WriteString(w, `{"error":"boom"}`)
		}
	}))
	defer srv.Close()
	s, err := NewNtfySender(NtfyConfig{ServerURL: srv.URL, Token: "tk_tok"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.Send(context.Background(), Message{Title: "Hi", Body: "hello", Topic: "alerts", Urgency: "high", Icon: "https://x/icon.png", URL: "https://x/open"})
	if err != nil {
		t.Fatal(err)
	}
	if id != "ntfy-id-1" || path != "/alerts" || auth != "Bearer tk_tok" || title != "Hi" || prio != "5" || icon == "" || click != "https://x/open" || string(body) != "hello" {
		t.Fatalf("id=%q path=%q auth=%q title=%q prio=%q icon=%q click=%q body=%q", id, path, auth, title, prio, icon, click, body)
	}
	status.Store(429)
	if _, err := s.Send(context.Background(), Message{Body: "x", Topic: "alerts"}); !IsTransient(err) {
		t.Fatalf("429 err=%v want transient", err)
	}
	status.Store(400)
	if _, err := s.Send(context.Background(), Message{Body: "x", Topic: "alerts"}); !IsPermanent(err) {
		t.Fatalf("400 err=%v want permanent", err)
	}
	if _, err := NewNtfySender(NtfyConfig{}); err == nil {
		t.Fatal("missing server URL accepted")
	}
}

func TestGotifySend(t *testing.T) {
	var path, key string
	var payload map[string]any
	var status atomic.Int32
	status.Store(200)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, key = r.URL.Path, r.Header.Get("X-Gotify-Key")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &payload)
		code := int(status.Load())
		w.WriteHeader(code)
		if code == 200 {
			_, _ = io.WriteString(w, `{"id":42}`)
		}
	}))
	defer srv.Close()
	s, err := NewGotifySender(GotifyConfig{ServerURL: srv.URL, Token: "app-token"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.Send(context.Background(), Message{Title: "Hi", Body: "hello", Urgency: "low", Data: map[string]string{"k": "v"}})
	if err != nil {
		t.Fatal(err)
	}
	if id != "42" || path != "/message" || key != "app-token" {
		t.Fatalf("id=%q path=%q key=%q", id, path, key)
	}
	if payload["title"] != "Hi" || payload["message"] != "hello" || payload["priority"] != float64(3) {
		t.Fatalf("payload=%v", payload)
	}
	status.Store(500)
	if _, err := s.Send(context.Background(), Message{Title: "x", Body: "y"}); !IsTransient(err) {
		t.Fatalf("500 err=%v want transient", err)
	}
	status.Store(401)
	if _, err := s.Send(context.Background(), Message{Title: "x", Body: "y"}); !IsPermanent(err) {
		t.Fatalf("401 err=%v want permanent", err)
	}
}
