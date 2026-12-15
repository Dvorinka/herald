package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestGraphSourceValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "g", "type": "graph", "credentials": map[string]any{},
	}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "access_token") {
		t.Fatalf("graph without token: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "g", "type": "graph", "host": "http://graph.example.com",
		"credentials": map[string]any{"access_token": "tok"},
	}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "https") {
		t.Fatalf("graph cleartext host: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "g", "type": "graph", "username": "owner@example.com",
		"credentials": map[string]any{"access_token": "graph-secret-token"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create graph source: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "graph-secret-token") {
		t.Fatalf("graph create response leaks token: %s", rec.Body)
	}
	var out struct {
		Type           string `json:"type"`
		CredentialsSet bool   `json:"credentials_set"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Type != "graph" || !out.CredentialsSet {
		t.Fatalf("created graph source: %+v", out)
	}
}
