package provider

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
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
		stringToSign := strings.Join([]string{"POST", pathAndQuery, gotDate + ";" + r.Host + ";" + hex.EncodeToString(sum[:])}, "\n")
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(stringToSign))
		want := "HMAC-SHA256 SignedHeaders=x-ms-date;host;x-ms-content-sha256&Signature=" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
		if gotAuth != want {
			t.Errorf("signature mismatch:\n got %s\nwant %s", gotAuth, want)
		}
		if gotHash != hex.EncodeToString(sum[:]) {
			t.Errorf("content hash %q", gotHash)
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
