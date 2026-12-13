package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

type capturedResendRequest struct {
	path string
	auth string
	body map[string]any
	raw  []byte
}

func fakeResend(t *testing.T, status int, response string, captured *capturedResendRequest) *httptest.Server {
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

func TestResendSendRequestShape(t *testing.T) {
	var captured capturedResendRequest
	srv := fakeResend(t, http.StatusOK, `{"id":"re_abc123"}`, &captured)
	p, err := NewResend(ResendConfig{APIKey: "re_test_key", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Send(context.Background(), postmarkTestMessage(t))
	if err != nil {
		t.Fatal(err)
	}
	if id != "re_abc123" {
		t.Fatalf("message id = %q, want re_abc123", id)
	}
	if captured.path != "/emails" || captured.auth != "Bearer re_test_key" {
		t.Fatalf("path=%q auth=%q", captured.path, captured.auth)
	}
	body := captured.body
	if body["from"] != `"App" <app@example.com>` || body["subject"] != "Welcome" ||
		body["text"] != "hello text" || body["html"] != "<p>hello</p>" || body["reply_to"] != "reply@example.com" {
		t.Fatalf("scalar fields wrong (body %s)", captured.raw)
	}
	for field, want := range map[string]string{"to": "to@example.com", "cc": "cc@example.com", "bcc": "bcc@example.com"} {
		got, _ := body[field].([]any)
		if len(got) != 1 || got[0] != want {
			t.Fatalf("%s = %v (body %s)", field, got, captured.raw)
		}
	}
	tags, _ := body["tags"].([]any)
	if len(tags) != 1 {
		t.Fatalf("tags = %v (body %s)", tags, captured.raw)
	}
	tag, _ := tags[0].(map[string]any)
	if tag["name"] != "herald_email_id" || tag["value"] != "em_postmark1" {
		t.Fatalf("correlation tag = %v (body %s)", tag, captured.raw)
	}
	headers, _ := body["headers"].(map[string]any)
	if headers["X-Custom"] != "42" {
		t.Fatalf("headers = %v (body %s)", headers, captured.raw)
	}
}

func TestResendErrorClassification(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		response  string
		transient bool
		recipient string
	}{
		{"validation", 422, `{"statusCode":422,"name":"validation_error","message":"Invalid to field"}`, false, ""},
		{"unauthorized", 401, `{"statusCode":401,"name":"invalid_api_key","message":"Bad API key"}`, false, ""},
		{"rate limited", 429, `{"statusCode":429,"name":"rate_limit_exceeded","message":"slow down"}`, true, ""},
		{"server error", 500, `{"statusCode":500,"name":"internal_server_error","message":"boom"}`, true, ""},
		{"recipient named", 422, `{"statusCode":422,"name":"validation_error","message":"to@example.com is not a valid address"}`, false, "to@example.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var captured capturedResendRequest
			srv := fakeResend(t, tc.status, tc.response, &captured)
			p, err := NewResend(ResendConfig{APIKey: "k", BaseURL: srv.URL})
			if err != nil {
				t.Fatal(err)
			}
			_, err = p.Send(context.Background(), postmarkTestMessage(t))
			if err == nil {
				t.Fatal("expected error")
			}
			if IsTransient(err) != tc.transient {
				t.Fatalf("transient=%v err=%v, want transient=%v", IsTransient(err), err, tc.transient)
			}
			if got := RejectedRecipient(err); got != tc.recipient {
				t.Fatalf("recipient = %q, want %q", got, tc.recipient)
			}
		})
	}
}

func TestResendTestConnection(t *testing.T) {
	var captured capturedResendRequest
	srv := fakeResend(t, http.StatusOK, `{"object":"list","data":[]}`, &captured)
	p, err := NewResend(ResendConfig{APIKey: "k", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.TestConnection(context.Background()); err != nil {
		t.Fatal(err)
	}
	if captured.path != "/domains" || captured.auth != "Bearer k" {
		t.Fatalf("probe path=%q auth=%q", captured.path, captured.auth)
	}

	var bad capturedResendRequest
	srv2 := fakeResend(t, http.StatusUnauthorized, `{"statusCode":401,"name":"invalid_api_key","message":"no"}`, &bad)
	p2, _ := NewResend(ResendConfig{APIKey: "k", BaseURL: srv2.URL})
	if err := p2.TestConnection(context.Background()); !IsPermanent(err) {
		t.Fatalf("401 probe permanent=%v err=%v", IsPermanent(err), err)
	}
}

func TestNewResendRequiresAPIKey(t *testing.T) {
	if _, err := NewResend(ResendConfig{}); err == nil {
		t.Fatal("empty api key accepted")
	}
	if _, err := NewResend(ResendConfig{APIKey: "  "}); err == nil {
		t.Fatal("blank api key accepted")
	}
}
