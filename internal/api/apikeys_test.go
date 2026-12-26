package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

var (
	generatedKeyShape = regexp.MustCompile(`^hk_live_[a-z2-7]{52}$`)
	secretInResponse  = regexp.MustCompile(`hk_(?:live|test)_[a-z2-7]{8,}`)
)

func bodyForLog(rec *httptest.ResponseRecorder) string {
	return secretInResponse.ReplaceAllString(rec.Body.String(), "hk_<redacted>")
}

func apiKeyErrorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("error response is not JSON: %s", bodyForLog(rec))
	}
	return body.Error.Code
}

func TestAPIKeyLifecycleContract(t *testing.T) {
	d := deps(testdb.New(t))
	adminToken := projectAndKey(t, d)
	r := New(d)
	ctx := context.Background()

	var adminKeyID string
	if err := d.DB.QueryRow(ctx, `SELECT id FROM api_keys WHERE hash = $1`, apikey.Hash(adminToken)).Scan(&adminKeyID); err != nil {
		t.Fatal(err)
	}
	self := jsonRequest(t, r, "DELETE", "/v1/api-keys/"+adminKeyID, adminToken, nil, nil)
	if self.Code != http.StatusBadRequest || apiKeyErrorCode(t, self) != "cannot_revoke_current_key" {
		t.Fatalf("revoking the caller's own key: %d %s", self.Code, bodyForLog(self))
	}
	if rec := jsonRequest(t, r, "GET", "/v1/api-keys", adminToken, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("self-revoke attempt disabled the key: %d %s", rec.Code, bodyForLog(rec))
	}

	rec := jsonRequest(t, r, "POST", "/v1/api-keys", adminToken, map[string]any{
		"name":   "app key",
		"scopes": []string{"send", "read", "inbound"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create api key: %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), `"hash"`) {
		t.Fatal("create response exposes a hash")
	}
	var created struct {
		ID         string   `json:"id"`
		Name       string   `json:"name"`
		Prefix     string   `json:"prefix"`
		Key        string   `json:"key"`
		Scopes     []string `json:"scopes"`
		CreatedAt  string   `json:"created_at"`
		LastUsedAt *string  `json:"last_used_at"`
		RevokedAt  *string  `json:"revoked_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("create response is not JSON: %v", err)
	}
	if created.ID == "" || created.Name != "app key" || !generatedKeyShape.MatchString(created.Key) {
		t.Fatal("bad create response")
	}
	if created.Prefix != created.Key[:len("hk_live_")+4] {
		t.Fatalf("prefix %q does not match the generated key shape", created.Prefix)
	}
	if !slices.Equal(created.Scopes, []string{"send", "read", "inbound"}) {
		t.Fatalf("scopes %v", created.Scopes)
	}
	if _, err := time.Parse(time.RFC3339, created.CreatedAt); err != nil {
		t.Fatalf("created_at is not RFC 3339: %q", created.CreatedAt)
	}
	if created.LastUsedAt != nil || created.RevokedAt != nil {
		t.Fatalf("new key timestamps: last_used=%v revoked=%v", created.LastUsedAt, created.RevokedAt)
	}

	var storedHash []byte
	if err := d.DB.QueryRow(ctx, `SELECT hash FROM api_keys WHERE id = $1`, created.ID).Scan(&storedHash); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(storedHash, apikey.Hash(created.Key)) {
		t.Fatal("stored hash is not the SHA-256 of the generated key")
	}

	if rec := jsonRequest(t, r, "GET", "/v1/emails", created.Key, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("newly created read-scoped key cannot read: %d %s", rec.Code, bodyForLog(rec))
	}

	rec = jsonRequest(t, r, "GET", "/v1/api-keys", adminToken, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list api keys: %d %s", rec.Code, bodyForLog(rec))
	}
	var listed struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatalf("list response is not JSON: %v", err)
	}
	found := false
	for _, item := range listed.Data {
		if _, ok := item["key"]; ok {
			t.Fatal("list response exposes a key secret")
		}
		if _, ok := item["hash"]; ok {
			t.Fatal("list response exposes a key hash")
		}
		if item["id"] == created.ID {
			found = true
			if item["prefix"] != created.Prefix {
				t.Fatalf("listed prefix %v, want %q", item["prefix"], created.Prefix)
			}
		}
	}
	if !found {
		t.Fatal("created key missing from list")
	}

	rec = jsonRequest(t, r, "DELETE", "/v1/api-keys/"+created.ID, adminToken, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("revoke api key: %d %s", rec.Code, bodyForLog(rec))
	}
	if rec := jsonRequest(t, r, "GET", "/v1/emails", created.Key, nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked key still authenticates: %d %s", rec.Code, bodyForLog(rec))
	}
	rec = jsonRequest(t, r, "DELETE", "/v1/api-keys/"+created.ID, adminToken, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("second revoke: %d %s", rec.Code, bodyForLog(rec))
	}

	rec = jsonRequest(t, r, "GET", "/v1/api-keys", adminToken, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list after revoke: %d %s", rec.Code, bodyForLog(rec))
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	found = false
	for _, item := range listed.Data {
		if item["id"] == created.ID {
			found = true
			if item["revoked_at"] == nil || item["revoked_at"] == "" {
				t.Fatal("revoked key has no revoked_at in list")
			}
		}
	}
	if !found {
		t.Fatal("revoked key missing from audit list")
	}
}

func TestAPIKeyCreationValidation(t *testing.T) {
	d := deps(testdb.New(t))
	adminToken := projectAndKey(t, d)
	r := New(d)

	cases := []struct {
		name string
		body map[string]any
	}{
		{"missing name", map[string]any{"scopes": []string{"send"}}},
		{"blank name", map[string]any{"name": "  ", "scopes": []string{"send"}}},
		{"long name", map[string]any{"name": strings.Repeat("x", 121), "scopes": []string{"send"}}},
		{"unknown scope", map[string]any{"name": "app", "scopes": []string{"send", "owner"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := jsonRequest(t, r, "POST", "/v1/api-keys", adminToken, tc.body, nil)
			if rec.Code != http.StatusBadRequest || apiKeyErrorCode(t, rec) != "invalid_request" {
				t.Fatalf("%d %s, want 400 invalid_request", rec.Code, bodyForLog(rec))
			}
		})
	}

	for _, body := range []map[string]any{
		{"name": "default-scopes-omitted"},
		{"name": "default-scopes-empty", "scopes": []string{}},
	} {
		rec := jsonRequest(t, r, "POST", "/v1/api-keys", adminToken, body, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("default scopes key %v: %d %s", body, rec.Code, rec.Body)
		}
		var created struct {
			Scopes []string `json:"scopes"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
			t.Fatal(err)
		}
		if len(created.Scopes) != 1 || created.Scopes[0] != "read" {
			t.Fatalf("default scopes = %v, want [read] (tokens default read-only)", created.Scopes)
		}
	}

	rec := jsonRequest(t, r, "POST", "/v1/api-keys", adminToken, map[string]any{
		"name":   strings.Repeat("ř", 120),
		"scopes": []string{"read"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("120-character multibyte name rejected: %d", rec.Code)
	}
	rec = jsonRequest(t, r, "POST", "/v1/api-keys", adminToken, map[string]any{
		"name":   strings.Repeat("ř", 121),
		"scopes": []string{"read"},
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("121-character multibyte name accepted: %d", rec.Code)
	}

	rec = jsonRequest(t, r, "POST", "/v1/api-keys", adminToken, map[string]any{
		"name":   "every scope",
		"scopes": []string{"send", "read", "inbound", "admin"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create with every documented scope: %d", rec.Code)
	}
	var created struct {
		Scopes []string `json:"scopes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(created.Scopes, []string{"send", "read", "inbound", "admin"}) {
		t.Fatalf("scopes %v", created.Scopes)
	}
}

func TestAPIKeyManagementRequiresAdminScope(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	p, _, adminToken, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	target, targetToken, err := d.Store.CreateAPIKey(ctx, p.ID, "target", []apikey.Scope{apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	cases := []struct {
		name   string
		scopes []apikey.Scope
	}{
		{"send only", []apikey.Scope{apikey.Send}},
		{"read only", []apikey.Scope{apikey.Read}},
		{"inbound only", []apikey.Scope{apikey.Inbound}},
		{"all non-admin scopes", []apikey.Scope{apikey.Send, apikey.Read, apikey.Inbound}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, token, err := d.Store.CreateAPIKey(ctx, p.ID, tc.name, tc.scopes, apikey.Live)
			if err != nil {
				t.Fatal(err)
			}
			requests := []struct {
				method string
				path   string
				body   any
			}{
				{"POST", "/v1/api-keys", map[string]any{"name": "denied", "scopes": []string{"read"}}},
				{"GET", "/v1/api-keys", nil},
				{"DELETE", "/v1/api-keys/" + target.ID, nil},
			}
			for _, req := range requests {
				rec := jsonRequest(t, r, req.method, req.path, token, req.body, nil)
				if rec.Code != http.StatusForbidden || apiKeyErrorCode(t, rec) != "forbidden" {
					t.Fatalf("%s %s: %d %s, want 403 forbidden", req.method, req.path, rec.Code, bodyForLog(rec))
				}
			}
		})
	}

	if rec := jsonRequest(t, r, "GET", "/v1/api-keys", adminToken, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("admin key cannot list keys: %d %s", rec.Code, bodyForLog(rec))
	}
	if rec := jsonRequest(t, r, "GET", "/v1/emails", targetToken, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("target key was altered by forbidden management attempts: %d %s", rec.Code, bodyForLog(rec))
	}
}

func TestAPIKeysAreProjectScoped(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	_, _, acmeAdmin, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, _, globexAdmin, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/api-keys", acmeAdmin, map[string]any{
		"name":   "acme reader",
		"scopes": []string{"read"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create acme key: %d", rec.Code)
	}
	var created struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	rec = jsonRequest(t, r, "GET", "/v1/api-keys", globexAdmin, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("globex list: %d %s", rec.Code, bodyForLog(rec))
	}
	if strings.Contains(rec.Body.String(), created.ID) {
		t.Fatal("globex can see acme key metadata")
	}
	rec = jsonRequest(t, r, "DELETE", "/v1/api-keys/"+created.ID, globexAdmin, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("globex revoke acme key: %d %s", rec.Code, bodyForLog(rec))
	}
	if rec := jsonRequest(t, r, "GET", "/v1/emails", created.Key, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("cross-project revoke attempt disabled the key: %d %s", rec.Code, bodyForLog(rec))
	}
	rec = jsonRequest(t, r, "DELETE", "/v1/api-keys/"+created.ID, acmeAdmin, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("owning project revoke: %d %s", rec.Code, bodyForLog(rec))
	}
}
