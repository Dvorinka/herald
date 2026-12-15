package graphmail

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDeltaRejectsOffOriginNextLink(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"value":           []map[string]any{},
			"@odata.nextLink": "https://evil.example.com/steal",
		})
	}))
	defer srv.Close()
	c, err := New(Config{BaseURL: srv.URL, AccessToken: "tok", HTTPClient: srv.Client(), AllowInsecureHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	page, err := c.DeltaPage(context.Background(), "me", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if page.NextLink == "" {
		t.Fatal("expected nextLink passthrough")
	}
	if _, err := c.DeltaPage(context.Background(), "me", "", page.NextLink); err == nil || !strings.Contains(err.Error(), "off-origin") {
		t.Fatalf("off-origin nextLink err = %v, want refusal", err)
	}
}

func TestDeltaTokenExtraction(t *testing.T) {
	tok, err := DeltaToken("https://graph.microsoft.com/v1.0/users/me/messages/delta?$deltatoken=abc123")
	if err != nil || tok != "abc123" {
		t.Fatalf("tok=%q err=%v", tok, err)
	}
	if _, err := DeltaToken("https://graph.microsoft.com/v1.0/users/me/messages/delta"); err == nil {
		t.Fatal("link without token accepted")
	}
}

func TestNewRequiresTokenAndHTTPS(t *testing.T) {
	if _, err := New(Config{BaseURL: "https://graph.microsoft.com"}); err == nil {
		t.Fatal("tokenless client accepted")
	}
	if _, err := New(Config{BaseURL: "http://graph.microsoft.com", AccessToken: "x"}); err == nil {
		t.Fatal("cleartext base accepted without opt-in")
	}
}
