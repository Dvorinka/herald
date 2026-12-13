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

type capturedSparkPostRequest struct {
	path string
	auth string
	body map[string]any
	raw  []byte
}

func fakeSparkPost(t *testing.T, status int, response string, captured *capturedSparkPostRequest) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		captured.path = r.URL.Path
		captured.auth = r.Header.Get("Authorization")
		captured.raw = raw
		_ = json.Unmarshal(raw, &captured.body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSparkPostSendRequestShape(t *testing.T) {
	var captured capturedSparkPostRequest
	srv := fakeSparkPost(t, http.StatusOK, `{"results":[{"id":"abc123","total_accepted_recipients":3,"total_rejected_recipients":0}]}`, &captured)
	p, err := NewSparkPost(SparkPostConfig{APIKey: "sp-test-key", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Send(context.Background(), postmarkTestMessage(t))
	if err != nil {
		t.Fatal(err)
	}
	if id != "abc123" {
		t.Fatalf("transmission id = %q, want abc123", id)
	}
	if captured.path != "/transmissions" || captured.auth != "Bearer sp-test-key" {
		t.Fatalf("path=%q auth=%q", captured.path, captured.auth)
	}
	body := captured.body
	recipients, _ := body["recipients"].([]any)
	if len(recipients) != 3 {
		t.Fatalf("recipients = %v (body %s)", recipients, captured.raw)
	}
	// BCC recipient carries header_to with the visible To address.
	last, _ := recipients[2].(map[string]any)
	if last["header_to"] != "to@example.com" {
		t.Fatalf("bcc recipient = %v (body %s)", last, captured.raw)
	}
	content, _ := body["content"].(map[string]any)
	from, _ := content["from"].(map[string]any)
	if from["email"] != "app@example.com" || from["name"] != "App" {
		t.Fatalf("from = %v (body %s)", from, captured.raw)
	}
	if content["subject"] != "Welcome" || content["text"] != "hello text" || content["html"] != "<p>hello</p>" {
		t.Fatalf("content fields wrong (body %s)", captured.raw)
	}
	replyTo, _ := content["reply_to"].(map[string]any)
	if replyTo["email"] != "reply@example.com" {
		t.Fatalf("reply_to = %v (body %s)", replyTo, captured.raw)
	}
	metadata, _ := body["metadata"].(map[string]any)
	if metadata["herald_email_id"] != "em_postmark1" {
		t.Fatalf("metadata = %v (body %s)", metadata, captured.raw)
	}
	headers, _ := content["headers"].(map[string]any)
	if headers["X-Custom"] != "42" {
		t.Fatalf("headers = %v (body %s)", headers, captured.raw)
	}
}

func TestSparkPostErrorClassification(t *testing.T) {
	var captured capturedSparkPostRequest
	srv := fakeSparkPost(t, http.StatusBadRequest, `{"errors":[{"code":104,"message":"to@example.com is invalid","description":"bad recipient"}]}`, &captured)
	p, err := NewSparkPost(SparkPostConfig{APIKey: "k", BaseURL: srv.URL})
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

func TestSparkPostTransientClassification(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError} {
		var captured capturedSparkPostRequest
		srv := fakeSparkPost(t, status, `{"errors":[{"code":1,"message":"try later"}]}`, &captured)
		p, err := NewSparkPost(SparkPostConfig{APIKey: "k", BaseURL: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Send(context.Background(), postmarkTestMessage(t)); err == nil || !IsTransient(err) {
			t.Fatalf("status %d err = %v, want transient", status, err)
		}
	}
}

func TestSparkPostTestConnection(t *testing.T) {
	var captured capturedSparkPostRequest
	srv := fakeSparkPost(t, http.StatusOK, `{}`, &captured)
	p, err := NewSparkPost(SparkPostConfig{APIKey: "k", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.TestConnection(context.Background()); err != nil {
		t.Fatal(err)
	}
	if captured.path != "/account" {
		t.Fatalf("path = %q, want /account", captured.path)
	}
	if captured.auth != "Bearer k" {
		t.Fatalf("auth = %q", captured.auth)
	}
}
