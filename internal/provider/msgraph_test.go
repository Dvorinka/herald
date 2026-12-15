package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMSGraphSendMIMEUpload(t *testing.T) {
	var path, auth, ct string
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth, ct = r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type")
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	p, err := NewMSGraph(MSGraphConfig{User: "sender@example.com", AccessToken: "tok", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	msg := postmarkTestMessage(t)
	id, err := p.Send(context.Background(), msg)
	if err != nil {
		t.Fatal(err)
	}
	if id != msg.ID {
		t.Fatalf("id %q want correlation id %q (202 no-body)", id, msg.ID)
	}
	if path != "/v1.0/users/sender@example.com/sendMail" || auth != "Bearer tok" || ct != "text/plain" {
		t.Fatalf("path=%q auth=%q ct=%q", path, auth, ct)
	}
	decoded, err := base64.StdEncoding.DecodeString(string(body))
	if err != nil {
		t.Fatalf("body not base64 raw MIME: err=%v", err)
	}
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

func TestMSGraphEnvelopeRegression(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	p, err := NewMSGraph(MSGraphConfig{AccessToken: "tok", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Send(context.Background(), envelopeTestMessage()); err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.StdEncoding.DecodeString(string(body))
	if err != nil {
		t.Fatal(err)
	}
	s := string(decoded)
	for _, want := range []string{"Bcc: bcc@example.com", "body text\r\n"} {
		if !strings.Contains(s, want) {
			t.Fatalf("graph raw missing %q:\n%s", want, s)
		}
	}
	for _, unwanted := range []string{"stale@example.com", "stale-cc@example.com", "DKIM-Signature"} {
		if strings.Contains(s, unwanted) {
			t.Fatalf("graph raw leaked %q:\n%s", unwanted, s)
		}
	}
	bad := envelopeTestMessage()
	bad.CC = []string{"cc@example.com\nBcc: evil@example.com"}
	if _, err := p.Send(context.Background(), bad); !IsPermanent(err) {
		t.Fatalf("injection err=%v want permanent", err)
	}
	empty := envelopeTestMessage()
	empty.To, empty.CC, empty.BCC = nil, nil, nil
	if _, err := p.Send(context.Background(), empty); !IsPermanent(err) {
		t.Fatalf("empty envelope err=%v want permanent", err)
	}
}

func TestMSGraphTokenSourceAndClassification(t *testing.T) {
	for _, tc := range []struct {
		status    int
		transient bool
	}{
		{429, true}, {500, true}, {400, false}, {401, false}, {422, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, `{"error":{"message":"boom"}}`)
		}))
		p, err := NewMSGraph(MSGraphConfig{BaseURL: srv.URL, TokenSource: func(context.Context) (string, error) { return "src-tok", nil }})
		if err != nil {
			t.Fatal(err)
		}
		_, err = p.Send(context.Background(), postmarkTestMessage(t))
		srv.Close()
		if err == nil || IsTransient(err) != tc.transient {
			t.Fatalf("status %d err=%v transient=%v", tc.status, err, tc.transient)
		}
	}
	if _, err := NewMSGraph(MSGraphConfig{}); err == nil {
		t.Fatal("missing token accepted")
	}
	_ = strings.Contains
}
