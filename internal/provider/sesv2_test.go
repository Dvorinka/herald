package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type capturedSESv2 struct {
	path   string
	auth   string
	body   map[string]any
	raw    []byte
	method string
}

func fakeSESv2(t *testing.T, status int, response string, captured *capturedSESv2) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		captured.path, captured.method, captured.raw = r.URL.Path, r.Method, raw
		captured.auth = r.Header.Get("Authorization")
		_ = json.Unmarshal(raw, &captured.body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newTestSESv2(t *testing.T, srv *httptest.Server) *SESv2 {
	t.Helper()
	p, err := NewSESv2(SESv2Config{Region: "eu-west-1", AccessKeyID: "AKID", SecretAccessKey: "secret", BaseURL: srv.URL, Now: func() time.Time { return time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSESv2SendRequestShape(t *testing.T) {
	var captured capturedSESv2
	srv := fakeSESv2(t, http.StatusOK, `{"MessageId":"01000190-example"}`, &captured)
	p := newTestSESv2(t, srv)
	msg := postmarkTestMessage(t)
	id, err := p.Send(context.Background(), msg)
	if err != nil {
		t.Fatal(err)
	}
	if id != "01000190-example" || captured.path != "/v2/email/outbound-emails" || captured.method != http.MethodPost {
		t.Fatalf("id=%q path=%q method=%q", id, captured.path, captured.method)
	}
	if !strings.HasPrefix(captured.auth, "AWS4-HMAC-SHA256 Credential=AKID/20261212/eu-west-1/ses/aws4_request, SignedHeaders=host;x-amz-content-sha256;x-amz-date, Signature=") {
		t.Fatalf("auth = %q", captured.auth)
	}
	content, _ := captured.body["Content"].(map[string]any)
	rawPart, _ := content["Raw"].(map[string]any)
	data, _ := base64.StdEncoding.DecodeString(rawPart["Data"].(string))
	if string(data) != string(msg.Raw) {
		t.Fatalf("raw round-trip mismatch: %q vs %q", data, msg.Raw)
	}
	tags, _ := captured.body["EmailTags"].([]any)
	if len(tags) != 1 {
		t.Fatalf("tags = %v", tags)
	}
	tag, _ := tags[0].(map[string]any)
	if tag["Name"] != "herald-email-id" || tag["Value"] != msg.ID {
		t.Fatalf("tag = %v", tag)
	}
}

func TestSESv2ErrorClassification(t *testing.T) {
	run := func(status int, body string) error {
		var c capturedSESv2
		p := newTestSESv2(t, fakeSESv2(t, status, body, &c))
		_, err := p.Send(context.Background(), postmarkTestMessage(t))
		return err
	}
	if err := run(400, `{"__type":"BadRequestException","message":"to@example.com is not a valid address"}`); err == nil || IsTransient(err) || RejectedRecipient(err) != "to@example.com" {
		t.Fatalf("400 recipient err = %v transient=%v recipient=%q", err, err != nil && IsTransient(err), RejectedRecipient(err))
	}
	for _, tc := range []struct {
		status int
		body   string
	}{
		{429, `{"__type":"TooManyRequestsException","message":"slow down"}`},
		{500, `{"__type":"InternalServerException","message":"boom"}`},
		{400, `{"__type":"BadRequestException","message":"Throttling: rate exceeded"}`},
	} {
		if err := run(tc.status, tc.body); err == nil || !IsTransient(err) {
			t.Fatalf("status %d err = %v, want transient", tc.status, err)
		}
	}
}

func TestSESv2TestConnection(t *testing.T) {
	var captured capturedSESv2
	p := newTestSESv2(t, fakeSESv2(t, http.StatusOK, `{"SendingEnabled":true}`, &captured))
	if err := p.TestConnection(context.Background()); err != nil {
		t.Fatal(err)
	}
	if captured.path != "/v2/email/account-sending-enabled" || captured.method != http.MethodGet {
		t.Fatalf("path=%q method=%q", captured.path, captured.method)
	}
}

func TestSESv2NeedsCredentials(t *testing.T) {
	if _, err := NewSESv2(SESv2Config{}); err == nil {
		t.Fatal("want error")
	}
}
