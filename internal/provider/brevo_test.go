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

type capturedBrevoRequest struct {
	path   string
	apiKey string
	body   map[string]any
	raw    []byte
}

func fakeBrevo(t *testing.T, status int, response string, captured *capturedBrevoRequest) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		captured.path = r.URL.Path
		captured.apiKey = r.Header.Get("api-key")
		captured.raw = raw
		_ = json.Unmarshal(raw, &captured.body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestBrevoSendRequestShape(t *testing.T) {
	var captured capturedBrevoRequest
	srv := fakeBrevo(t, http.StatusCreated, `{"messageId":"<abc@brevo.com>"}`, &captured)
	p, err := NewBrevo(BrevoConfig{APIKey: "xkeysib-test", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Send(context.Background(), postmarkTestMessage(t))
	if err != nil {
		t.Fatal(err)
	}
	if id != "<abc@brevo.com>" {
		t.Fatalf("message id = %q, want <abc@brevo.com>", id)
	}
	if captured.path != "/smtp/email" || captured.apiKey != "xkeysib-test" {
		t.Fatalf("path=%q api-key=%q", captured.path, captured.apiKey)
	}
	body := captured.body
	sender, _ := body["sender"].(map[string]any)
	if sender["email"] != "app@example.com" || sender["name"] != "App" {
		t.Fatalf("sender = %v (body %s)", sender, captured.raw)
	}
	to, _ := body["to"].([]any)
	if len(to) != 1 {
		t.Fatalf("to = %v (body %s)", to, captured.raw)
	}
	if body["subject"] != "Welcome" || body["textContent"] != "hello text" || body["htmlContent"] != "<p>hello</p>" {
		t.Fatalf("content fields wrong (body %s)", captured.raw)
	}
	tags, _ := body["tags"].([]any)
	if len(tags) != 1 || tags[0] != "em_postmark1" {
		t.Fatalf("tags = %v (body %s)", tags, captured.raw)
	}
	headers, _ := body["headers"].(map[string]any)
	if headers["X-Custom"] != "42" {
		t.Fatalf("headers = %v (body %s)", headers, captured.raw)
	}
}

func TestBrevoErrorClassification(t *testing.T) {
	var captured capturedBrevoRequest
	srv := fakeBrevo(t, http.StatusBadRequest, `{"code":"invalid_parameter","message":"to@example.com is invalid"}`, &captured)
	p, err := NewBrevo(BrevoConfig{APIKey: "k", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Send(context.Background(), postmarkTestMessage(t))
	if err == nil {
		t.Fatal("want error")
	}
	if IsTransient(err) {
		t.Fatalf("400 naming recipient = transient %v, want permanent", err)
	}
	if !strings.Contains(err.Error(), "to@example.com") {
		t.Fatalf("err = %v", err)
	}
}

func TestBrevoTransientClassification(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError} {
		var captured capturedBrevoRequest
		srv := fakeBrevo(t, status, `{"code":"error","message":"try later"}`, &captured)
		p, err := NewBrevo(BrevoConfig{APIKey: "k", BaseURL: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Send(context.Background(), postmarkTestMessage(t)); err == nil || !IsTransient(err) {
			t.Fatalf("status %d err = %v, want transient", status, err)
		}
	}
}

func TestBrevoTestConnection(t *testing.T) {
	var captured capturedBrevoRequest
	srv := fakeBrevo(t, http.StatusOK, `{}`, &captured)
	p, err := NewBrevo(BrevoConfig{APIKey: "k", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.TestConnection(context.Background()); err != nil {
		t.Fatal(err)
	}
	if captured.path != "/account" {
		t.Fatalf("path = %q, want /account", captured.path)
	}
}
