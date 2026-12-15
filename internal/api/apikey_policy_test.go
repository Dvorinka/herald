package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestAPIKeyExpiryAndCIDR(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	// Bad expiry and bad CIDR are refused at create.
	rec := jsonRequest(t, r, "POST", "/v1/api-keys", key, map[string]any{
		"name": "x", "scopes": []string{"send"}, "expires_at": "not-a-time",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad expires_at: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/api-keys", key, map[string]any{
		"name": "x", "scopes": []string{"send"}, "allowed_cidrs": []string{"not-a-cidr"},
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad allowed_cidrs: %d %s", rec.Code, rec.Body)
	}
	future := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
	rec = jsonRequest(t, r, "POST", "/v1/api-keys", key, map[string]any{
		"name": "scoped", "scopes": []string{"send", "emails:read"}, "expires_at": future,
		"allowed_cidrs": []string{"203.0.113.7"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create scoped key: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID           string   `json:"id"`
		Key          string   `json:"key"`
		ExpiresAt    string   `json:"expires_at"`
		AllowedCIDRs []string `json:"allowed_cidrs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ExpiresAt == "" || len(created.AllowedCIDRs) != 1 || created.AllowedCIDRs[0] != "203.0.113.7/32" {
		t.Fatalf("created key policy fields: %+v", created)
	}
	if strings.Count(rec.Body.String(), created.Key) != 1 {
		t.Fatalf("plaintext key appears %d times, want exactly 1 (the key field)", strings.Count(rec.Body.String(), created.Key))
	}

	// From inside the allowlist the key authenticates.
	req := httptest.NewRequest("GET", "/v1/emails", nil)
	req.Header.Set("Authorization", "Bearer "+created.Key)
	req.RemoteAddr = "203.0.113.7:5555"
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req)
	if rec2.Code == http.StatusForbidden || rec2.Code == http.StatusUnauthorized {
		t.Fatalf("in-range request rejected: %d %s", rec2.Code, rec2.Body)
	}
	// From outside it is refused before the handler.
	req = httptest.NewRequest("GET", "/v1/emails", nil)
	req.Header.Set("Authorization", "Bearer "+created.Key)
	req.RemoteAddr = "198.51.100.9:5555"
	rec2 = httptest.NewRecorder()
	r.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusForbidden || !strings.Contains(rec2.Body.String(), "ip_not_allowed") {
		t.Fatalf("out-of-range request: %d %s, want 403 ip_not_allowed", rec2.Code, rec2.Body)
	}

	// Expire the key in the store: authentication now fails like a
	// revoked key, even from an allowed IP.
	if _, err := d.DB.Exec(context.Background(),
		`UPDATE api_keys SET expires_at = now() - interval '1 minute' WHERE id = $1`, created.ID); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest("GET", "/v1/emails", nil)
	req.Header.Set("Authorization", "Bearer "+created.Key)
	req.RemoteAddr = "203.0.113.7:5555"
	rec2 = httptest.NewRecorder()
	r.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("expired key: %d %s, want 401", rec2.Code, rec2.Body)
	}
}
