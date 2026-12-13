package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMailjetSendRequestShape(t *testing.T) {
	var path, auth string
	var body map[string]any
	var raw []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ = io.ReadAll(r.Body)
		path = r.URL.Path
		auth = r.Header.Get("Authorization")
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"Messages":[{"MessageID":"mj-123"}]}`)
	}))
	defer srv.Close()
	p, err := NewMailjet(MailjetConfig{APIKey: "pub", SecretKey: "sec", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Send(context.Background(), postmarkTestMessage(t))
	if err != nil {
		t.Fatal(err)
	}
	if id != "mj-123" {
		t.Fatalf("id=%q", id)
	}
	if path != "/send" || !strings.HasPrefix(auth, "Basic ") {
		t.Fatalf("path=%q auth=%q", path, auth)
	}
	msgs, _ := body["Messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("body %s", raw)
	}
	m := msgs[0].(map[string]any)
	if m["Subject"] != "Welcome" || m["TextPart"] != "hello text" || m["HTMLPart"] != "<p>hello</p>" || m["CustomID"] != "em_postmark1" {
		t.Fatalf("msg=%v", m)
	}
}

func TestMailjetErrorClassification(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"Messages":[{"Errors":["to@example.com invalid"]}]}`)
	}))
	defer srv.Close()
	p, _ := NewMailjet(MailjetConfig{APIKey: "k", SecretKey: "s", BaseURL: srv.URL})
	if _, err := p.Send(context.Background(), postmarkTestMessage(t)); err == nil || IsTransient(err) {
		t.Fatalf("err=%v want permanent", err)
	}
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer srv2.Close()
	p2, _ := NewMailjet(MailjetConfig{APIKey: "k", SecretKey: "s", BaseURL: srv2.URL})
	if _, err := p2.Send(context.Background(), postmarkTestMessage(t)); err == nil || !IsTransient(err) {
		t.Fatalf("err=%v want transient", err)
	}
}

func TestMailjetTestConnection(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { path = r.URL.Path; _, _ = io.WriteString(w, `{}`) }))
	defer srv.Close()
	p, _ := NewMailjet(MailjetConfig{APIKey: "k", SecretKey: "s", BaseURL: srv.URL})
	if err := p.TestConnection(context.Background()); err != nil {
		t.Fatal(err)
	}
	if path != "/senderslist" {
		t.Fatalf("path=%q", path)
	}
}
