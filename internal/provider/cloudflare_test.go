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

type capturedCloudflareRequest struct {
	path string
	auth string
	body map[string]any
	raw  []byte
}

func fakeCloudflare(t *testing.T, status int, response string, captured *capturedCloudflareRequest) *httptest.Server {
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

const cloudflareOKResponse = `{"success":true,"errors":[],"messages":[],"result":{"message_id":"<cf-msg-1@example.com>","delivered":["to@example.com"],"permanent_bounces":[],"queued":[],"suppressed_recipients":[]}}`

func TestCloudflareSendRequestShape(t *testing.T) {
	var captured capturedCloudflareRequest
	srv := fakeCloudflare(t, http.StatusOK, cloudflareOKResponse, &captured)
	p, err := NewCloudflare(CloudflareConfig{APIToken: "cf-token", AccountID: "acct123", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Send(context.Background(), postmarkTestMessage(t))
	if err != nil {
		t.Fatal(err)
	}
	if id != "<cf-msg-1@example.com>" {
		t.Fatalf("message id = %q, want <cf-msg-1@example.com>", id)
	}
	if captured.path != "/accounts/acct123/email/sending/send" || captured.auth != "Bearer cf-token" {
		t.Fatalf("path=%q auth=%q", captured.path, captured.auth)
	}
	body := captured.body
	from, _ := body["from"].(map[string]any)
	if from["address"] != "app@example.com" || from["name"] != "App" {
		t.Fatalf("from = %v (body %s)", from, captured.raw)
	}
	to, _ := body["to"].([]any)
	if len(to) != 1 {
		t.Fatalf("to = %v (body %s)", to, captured.raw)
	}
	if body["subject"] != "Welcome" || body["text"] != "hello text" || body["html"] != "<p>hello</p>" || body["reply_to"] != "reply@example.com" {
		t.Fatalf("content fields wrong (body %s)", captured.raw)
	}
	headers, _ := body["headers"].(map[string]any)
	if headers["X-Custom"] != "42" || headers["X-Herald-Email-Id"] != "em_postmark1" {
		t.Fatalf("headers = %v (body %s)", headers, captured.raw)
	}
}

func TestCloudflareErrorClassification(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		response  string
		transient bool
		recipient string
	}{
		{"invalid schema", 400, `{"success":false,"errors":[{"code":10001,"message":"email.sending.error.invalid_request_schema"}],"result":null}`, false, ""},
		{"unauthorized", 401, `{"success":false,"errors":[{"code":10101,"message":"email.sending.error.authentication.unauthorized"}],"result":null}`, false, ""},
		{"rate limited", 429, `{"success":false,"errors":[{"code":10004,"message":"email.sending.error.throttled"}],"result":null}`, true, ""},
		{"sending not ready", 409, `{"success":false,"errors":[{"code":10206,"message":"email.sending.error.email.sending_not_ready"}],"result":null}`, true, ""},
		{"server error", 500, `{"success":false,"errors":[{"code":10002,"message":"email.sending.error.internal_server"}],"result":null}`, true, ""},
		{"recipient named", 400, `{"success":false,"errors":[{"code":10202,"message":"to@example.com is not a valid address"}],"result":null}`, false, "to@example.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var captured capturedCloudflareRequest
			srv := fakeCloudflare(t, tc.status, tc.response, &captured)
			p, err := NewCloudflare(CloudflareConfig{APIToken: "tok", AccountID: "acct", BaseURL: srv.URL})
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
			if !strings.Contains(err.Error(), "cloudflare") {
				t.Fatalf("err = %v", err)
			}
		})
	}

	// A 2xx reporting only permanent bounces fails permanently, naming
	// the bounced recipient.
	var captured capturedCloudflareRequest
	srv := fakeCloudflare(t, http.StatusOK, `{"success":true,"errors":[],"result":{"message_id":"m1","delivered":[],"permanent_bounces":["to@example.com"],"queued":[],"suppressed_recipients":[]}}`, &captured)
	p, err := NewCloudflare(CloudflareConfig{APIToken: "tok", AccountID: "acct", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Send(context.Background(), postmarkTestMessage(t))
	if err == nil || !IsPermanent(err) || RejectedRecipient(err) != "to@example.com" {
		t.Fatalf("permanent_bounces-only err = %v recipient=%q", err, RejectedRecipient(err))
	}
}

func TestCloudflareTestConnection(t *testing.T) {
	var captured capturedCloudflareRequest
	srv := fakeCloudflare(t, http.StatusOK, `{"success":true,"result":{"id":"tok1","status":"active"}}`, &captured)
	p, err := NewCloudflare(CloudflareConfig{APIToken: "tok", AccountID: "acct", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.TestConnection(context.Background()); err != nil {
		t.Fatal(err)
	}
	if captured.path != "/accounts/acct/tokens/verify" || captured.auth != "Bearer tok" {
		t.Fatalf("probe path=%q auth=%q", captured.path, captured.auth)
	}

	var bad capturedCloudflareRequest
	srv2 := fakeCloudflare(t, http.StatusUnauthorized, `{"success":false,"errors":[{"code":9109,"message":"Invalid access token"}]}`, &bad)
	p2, _ := NewCloudflare(CloudflareConfig{APIToken: "tok", AccountID: "acct", BaseURL: srv2.URL})
	if err := p2.TestConnection(context.Background()); !IsPermanent(err) {
		t.Fatalf("401 probe permanent=%v err=%v", IsPermanent(err), err)
	}

	// User-owned tokens fail the account verify and succeed on /user/tokens/verify.
	seen := []string{}
	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Path, "/accounts/") {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"success":false,"errors":[{"code":9109,"message":"Invalid access token"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"success":true,"result":{"id":"tok1","status":"active"}}`)
	}))
	defer srv3.Close()
	p3, _ := NewCloudflare(CloudflareConfig{APIToken: "tok", AccountID: "acct", BaseURL: srv3.URL})
	if err := p3.TestConnection(context.Background()); err != nil {
		t.Fatalf("user token fallback: %v", err)
	}
	if len(seen) != 2 || seen[0] != "/accounts/acct/tokens/verify" || seen[1] != "/user/tokens/verify" {
		t.Fatalf("probe paths=%v", seen)
	}
}

func TestNewCloudflareRequiresTokenAndAccount(t *testing.T) {
	if _, err := NewCloudflare(CloudflareConfig{AccountID: "acct"}); err == nil {
		t.Fatal("empty token accepted")
	}
	if _, err := NewCloudflare(CloudflareConfig{APIToken: "tok"}); err == nil {
		t.Fatal("empty account id accepted")
	}
}
