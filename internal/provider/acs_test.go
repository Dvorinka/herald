package provider

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestACSSendSigning(t *testing.T) {
	key := []byte("test-access-key-bytes")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	var gotAuth, gotDate, gotHash, gotPath string
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotDate, gotHash = r.Header.Get("Authorization"), r.Header.Get("x-ms-date"), r.Header.Get("x-ms-content-sha256")
		gotPath = r.URL.Path + "?" + r.URL.RawQuery
		body, _ = io.ReadAll(r.Body)
		// Recompute signature server-side like Azure would.
		pathAndQuery := r.URL.Path + "?" + r.URL.RawQuery
		sum := sha256.Sum256(body)
		contentHash := base64.StdEncoding.EncodeToString(sum[:])
		stringToSign := strings.Join([]string{"POST", pathAndQuery, gotDate + ";" + r.Host + ";" + contentHash}, "\n")
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(stringToSign))
		want := "HMAC-SHA256 SignedHeaders=x-ms-date;host;x-ms-content-sha256&Signature=" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
		if gotAuth != want {
			t.Errorf("signature mismatch:\n got %s\nwant %s", gotAuth, want)
		}
		if gotHash != contentHash {
			t.Errorf("content hash %q want base64 %q", gotHash, contentHash)
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"id":"op-123","status":"Running"}`)
	}))
	defer srv.Close()
	p, err := NewACS(ACSConfig{AccessKey: base64.StdEncoding.EncodeToString(key), BaseURL: srv.URL, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Send(context.Background(), postmarkTestMessage(t))
	if err != nil {
		t.Fatal(err)
	}
	if id != "op-123" {
		t.Fatalf("id=%q", id)
	}
	if gotPath != "/emails:send?api-version=2023-03-31" || !strings.Contains(string(body), `"senderAddress":"app@example.com"`) {
		t.Fatalf("path=%q body=%s", gotPath, body)
	}
}

func TestACSClassification(t *testing.T) {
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
		p, err := NewACS(ACSConfig{AccessKey: "a2V5", BaseURL: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		_, err = p.Send(context.Background(), postmarkTestMessage(t))
		srv.Close()
		if err == nil || IsTransient(err) != tc.transient {
			t.Fatalf("status %d err=%v transient=%v", tc.status, err, tc.transient)
		}
	}
	if _, err := NewACS(ACSConfig{BaseURL: "https://x"}); err == nil {
		t.Fatal("missing key accepted")
	}
	if _, err := NewACS(ACSConfig{AccessKey: "a2V5"}); err == nil {
		t.Fatal("missing base URL accepted")
	}
}

func TestACSRecipientsFromEnvelope(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"id":"op-env"}`)
	}))
	defer srv.Close()
	p, err := NewACS(ACSConfig{AccessKey: "a2V5", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	// Raw MIME names stale recipients; envelope must win for To/Cc/Bcc.
	msg := Message{
		From: "sender@example.com",
		To:   []string{"to@example.com"},
		CC:   []string{"cc@example.com"},
		BCC:  []string{"bcc@example.com"},
		Raw:  []byte("From: sender@example.com\r\nTo: stale@example.com\r\nCc: stale-cc@example.com\r\nSubject: Hi\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nhello\r\n"),
	}
	id, err := p.Send(context.Background(), msg)
	if err != nil {
		t.Fatal(err)
	}
	if id != "op-env" {
		t.Fatalf("id=%q body=%s", id, body)
	}
	var decoded struct {
		Recipients struct {
			To  []map[string]string `json:"to"`
			Cc  []map[string]string `json:"cc"`
			Bcc []map[string]string `json:"bcc"`
		} `json:"recipients"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatal(err)
	}
	check := func(name string, got []map[string]string, want string) {
		t.Helper()
		if len(got) != 1 || got[0]["address"] != want {
			t.Fatalf("%s=%v want [%s] body=%s", name, got, want, body)
		}
	}
	check("to", decoded.Recipients.To, "to@example.com")
	check("cc", decoded.Recipients.Cc, "cc@example.com")
	check("bcc", decoded.Recipients.Bcc, "bcc@example.com")
	if strings.Contains(string(body), "stale") {
		t.Fatalf("stale raw recipient leaked: %s", body)
	}
	// Empty envelope is permanent (postmarkRequest guard) and BCC-only
	// sends when only Bcc is set.
	empty := msg
	empty.To, empty.CC, empty.BCC = nil, nil, nil
	if _, err := p.Send(context.Background(), empty); !IsPermanent(err) {
		t.Fatalf("empty envelope err=%v want permanent", err)
	}
	bccOnly := msg
	bccOnly.To, bccOnly.CC = nil, nil
	bccOnly.BCC = []string{"bcc@example.com"}
	if _, err := p.Send(context.Background(), bccOnly); err != nil {
		t.Fatalf("bcc-only envelope must send: %v body=%s", err, body)
	}
	if !strings.Contains(string(body), `"bcc":[{"address":"bcc@example.com"}]`) {
		t.Fatalf("bcc-only body wrong: %s", body)
	}
}
