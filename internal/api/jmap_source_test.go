package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestJMAPSourceValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	create := func(body map[string]any) *httptest.ResponseRecorder {
		return jsonRequest(t, r, "POST", "/v1/inbound-sources", key, body, nil)
	}

	// Missing host.
	rec := create(map[string]any{"name": "j", "type": "jmap", "credentials": map[string]any{"access_token": "tok"}})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "host") {
		t.Fatalf("jmap without host: %d %s", rec.Code, rec.Body)
	}
	// Cleartext host refused.
	rec = create(map[string]any{"name": "j", "type": "jmap", "host": "http://mail.example.com", "credentials": map[string]any{"access_token": "tok"}})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "https") {
		t.Fatalf("jmap cleartext host: %d %s", rec.Code, rec.Body)
	}
	// Neither token nor username+password.
	rec = create(map[string]any{"name": "j", "type": "jmap", "host": "https://mail.example.com", "credentials": map[string]any{}})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "access_token") {
		t.Fatalf("jmap without credentials: %d %s", rec.Code, rec.Body)
	}
	// Password without a username row field is not sign-in-able.
	rec = create(map[string]any{"name": "j", "type": "jmap", "host": "https://mail.example.com", "credentials": map[string]any{"password": "pw"}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("jmap password without username: %d %s", rec.Code, rec.Body)
	}
	// Bearer token works and is never returned.
	rec = create(map[string]any{"name": "j", "type": "jmap", "host": "https://mail.example.com", "credentials": map[string]any{"access_token": "jmap-secret-token"}})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create jmap source: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "jmap-secret-token") {
		t.Fatalf("jmap create response leaks token: %s", rec.Body)
	}
	var out struct {
		ID             string `json:"id"`
		Type           string `json:"type"`
		CredentialsSet bool   `json:"credentials_set"`
		Cursor         string `json:"cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Type != "jmap" || !out.CredentialsSet {
		t.Fatalf("created jmap source: %+v", out)
	}
	// Basic-auth shape works too.
	rec = create(map[string]any{"name": "j2", "type": "jmap", "host": "https://mail.example.com", "username": "user@example.com", "credentials": map[string]any{"password": "pw2"}})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create jmap basic source: %d %s", rec.Code, rec.Body)
	}
}
