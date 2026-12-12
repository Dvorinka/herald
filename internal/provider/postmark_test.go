package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/store"
)

type capturedPostmarkRequest struct {
	path   string
	token  string
	body   map[string]any
	raw    []byte
	server bool
}

func postmarkTestMessage(t *testing.T) Message {
	t.Helper()
	text := "hello text"
	html := "<p>hello</p>"
	replyTo := "reply@example.com"
	e := store.Email{
		ID: "em_postmark1", Sender: "App <app@example.com>", Subject: "Welcome",
		Text: &text, HTML: &html, ReplyTo: &replyTo,
		Headers: map[string]string{"X-Custom": "42"},
	}
	raw, err := BuildMIME(e, []string{"to@example.com"}, []string{"cc@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	return Message{
		ID: e.ID, From: "bounce@example.com",
		To: []string{"to@example.com"}, CC: []string{"cc@example.com"}, BCC: []string{"bcc@example.com"},
		Raw: raw,
	}
}

func fakePostmark(t *testing.T, status int, response string, captured *capturedPostmarkRequest) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		captured.path = r.URL.Path
		captured.token = r.Header.Get("X-Postmark-Server-Token")
		captured.raw = raw
		captured.server = r.URL.Path == "/server"
		_ = json.Unmarshal(raw, &captured.body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestPostmarkSendRequestShape(t *testing.T) {
	var captured capturedPostmarkRequest
	srv := fakePostmark(t, http.StatusOK, `{"MessageID":"pm-123","ErrorCode":0,"Message":"OK"}`, &captured)
	p, err := NewPostmark(PostmarkConfig{ServerToken: "secret-token", MessageStream: "outbound-test", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Send(context.Background(), postmarkTestMessage(t))
	if err != nil {
		t.Fatal(err)
	}
	if id != "pm-123" {
		t.Fatalf("message id = %q, want pm-123", id)
	}
	if captured.path != "/email" || captured.token != "secret-token" {
		t.Fatalf("path=%q token=%q", captured.path, captured.token)
	}
	body := captured.body
	checks := map[string]string{
		"From": "App <app@example.com>", "To": "to@example.com", "Cc": "cc@example.com",
		"Bcc": "bcc@example.com", "Subject": "Welcome", "Tag": "em_postmark1",
		"TextBody": "hello text", "HtmlBody": "<p>hello</p>", "ReplyTo": "reply@example.com",
		"MessageStream": "outbound-test",
	}
	for k, want := range checks {
		if got, _ := body[k].(string); got != want {
			t.Fatalf("%s = %q, want %q (body %s)", k, got, want, captured.raw)
		}
	}
	headers, _ := body["Headers"].([]any)
	found := false
	for _, h := range headers {
		m, _ := h.(map[string]any)
		if m["Name"] == "X-Custom" && m["Value"] == "42" {
			found = true
		}
		if name, _ := m["Name"].(string); strings.EqualFold(name, "Message-ID") || strings.EqualFold(name, "MIME-Version") {
			t.Fatalf("controlled header leaked to Postmark Headers: %v", m)
		}
	}
	if !found {
		t.Fatalf("custom header missing: %s", captured.raw)
	}
	if strings.Contains(captured.token, "x") && captured.token != "secret-token" {
		t.Fatal("token mangled")
	}
}

func TestPostmarkErrorClassification(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		response  string
		transient bool
		recipient string
	}{
		{"unprocessable", 422, `{"ErrorCode":300,"Message":"Invalid request"}`, false, ""},
		{"unauthorized", 401, `{"ErrorCode":10,"Message":"Bad server token"}`, false, ""},
		{"rate limited", 429, `{"ErrorCode":429,"Message":"slow down"}`, true, ""},
		{"server error", 500, `{"ErrorCode":500,"Message":"boom"}`, true, ""},
		{"recipient named", 422, `{"ErrorCode":300,"Message":"to@example.com is not a valid address"}`, false, "to@example.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var captured capturedPostmarkRequest
			srv := fakePostmark(t, tc.status, tc.response, &captured)
			p, err := NewPostmark(PostmarkConfig{ServerToken: "tok", BaseURL: srv.URL})
			if err != nil {
				t.Fatal(err)
			}
			_, err = p.Send(context.Background(), postmarkTestMessage(t))
			if err == nil {
				t.Fatal("expected error")
			}
			if IsTransient(err) != tc.transient || IsPermanent(err) == tc.transient {
				t.Fatalf("transient=%v permanent=%v err=%v, want transient=%v", IsTransient(err), IsPermanent(err), err, tc.transient)
			}
			if got := RejectedRecipient(err); got != tc.recipient {
				t.Fatalf("recipient = %q, want %q", got, tc.recipient)
			}
		})
	}

	// Network failure is transient.
	var captured capturedPostmarkRequest
	srv := fakePostmark(t, http.StatusOK, `{}`, &captured)
	deadURL := srv.URL
	srv.Close()
	p, err := NewPostmark(PostmarkConfig{ServerToken: "tok", BaseURL: deadURL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Send(context.Background(), postmarkTestMessage(t)); !IsTransient(err) {
		t.Fatalf("network error transient=%v err=%v", IsTransient(err), err)
	}
}

func TestPostmarkTestConnection(t *testing.T) {
	var captured capturedPostmarkRequest
	srv := fakePostmark(t, http.StatusOK, `{"ID":1}`, &captured)
	p, err := NewPostmark(PostmarkConfig{ServerToken: "tok", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.TestConnection(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !captured.server || captured.token != "tok" {
		t.Fatalf("probe path=%q token=%q", captured.path, captured.token)
	}

	var bad capturedPostmarkRequest
	srv2 := fakePostmark(t, http.StatusUnauthorized, `{"Message":"no"}`, &bad)
	p2, _ := NewPostmark(PostmarkConfig{ServerToken: "tok", BaseURL: srv2.URL})
	if err := p2.TestConnection(context.Background()); !IsPermanent(err) {
		t.Fatalf("401 probe permanent=%v err=%v", IsPermanent(err), err)
	}
}

func TestNewPostmarkRequiresToken(t *testing.T) {
	if _, err := NewPostmark(PostmarkConfig{}); err == nil {
		t.Fatal("empty token accepted")
	}
}
