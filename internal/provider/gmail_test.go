package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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
	if err != nil {
		t.Fatalf("raw field not base64url MIME: %v", err)
	}
	// Envelope fidelity: recipients (incl. Bcc, absent from the raw
	// MIME) come from msg, body is preserved verbatim.
	s := string(decoded)
	for _, want := range []string{"To: to@example.com\r\n", "Cc: cc@example.com\r\n", "Bcc: bcc@example.com\r\n", "Subject: Welcome\r\n"} {
		if !strings.Contains(s, want) {
			t.Fatalf("rewritten raw missing %q:\n%s", want, s)
		}
	}
	origBody := msg.Raw[bytes.Index(msg.Raw, []byte("\r\n\r\n"))+4:]
	if !bytes.HasSuffix(decoded, origBody) {
		t.Fatalf("body not preserved verbatim:\n%s", s)
	}
}

func TestGmailEnvelopeRegression(t *testing.T) {
	var payload map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &payload)
		_, _ = io.WriteString(w, `{"id":"gmail-msg-2"}`)
	}))
	defer srv.Close()
	p, err := NewGmail(GmailConfig{AccessToken: "tok", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Send(context.Background(), envelopeTestMessage()); err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(payload["raw"])
	if err != nil {
		t.Fatal(err)
	}
	s := string(decoded)
	for _, want := range []string{"Bcc: bcc@example.com", "body text\r\n"} {
		if !strings.Contains(s, want) {
			t.Fatalf("gmail raw missing %q:\n%s", want, s)
		}
	}
	for _, unwanted := range []string{"stale@example.com", "stale-cc@example.com", "DKIM-Signature"} {
		if strings.Contains(s, unwanted) {
			t.Fatalf("gmail raw leaked %q:\n%s", unwanted, s)
		}
	}
	// CRLF injection and empty envelope are permanent, no request sent.
	bad := envelopeTestMessage()
	bad.To = []string{"victim@example.com\r\nBcc: evil@example.com"}
	if _, err := p.Send(context.Background(), bad); !IsPermanent(err) {
		t.Fatalf("injection err=%v want permanent", err)
	}
	empty := envelopeTestMessage()
	empty.To, empty.CC, empty.BCC = nil, nil, nil
	if _, err := p.Send(context.Background(), empty); !IsPermanent(err) {
		t.Fatalf("empty envelope err=%v want permanent", err)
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
