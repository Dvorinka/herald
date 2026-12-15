package provider

import (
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
	if err != nil || string(decoded) != string(msg.Raw) {
		t.Fatalf("body not base64 raw MIME: err=%v", err)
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
