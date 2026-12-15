package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestGmailSourceValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "g", "type": "gmail", "credentials": map[string]any{},
	}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "access_token") {
		t.Fatalf("gmail without token: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "g", "type": "gmail", "host": "http://gmail.example.com",
		"credentials": map[string]any{"access_token": "tok"},
	}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "https") {
		t.Fatalf("gmail cleartext host: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "g", "type": "gmail", "username": "owner@example.com",
		"credentials": map[string]any{"access_token": "gmail-secret-token"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create gmail source: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "gmail-secret-token") {
		t.Fatalf("gmail create response leaks token: %s", rec.Body)
	}
	var out struct {
		Type           string `json:"type"`
		CredentialsSet bool   `json:"credentials_set"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Type != "gmail" || !out.CredentialsSet {
		t.Fatalf("created gmail source: %+v", out)
	}
}
