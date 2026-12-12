package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestCreateTestModeAPIKey(t *testing.T) {
	d := deps(testdb.New(t))
	adminToken := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/api-keys", adminToken, map[string]any{
		"name": "sandbox", "scopes": []string{"send", "read"}, "test": true,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create test key: %d %s", rec.Code, bodyForLog(rec))
	}
	var created struct {
		Key  string `json:"key"`
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.Key, "hk_test_") || created.Mode != "test" {
		t.Fatalf("test key shape: mode=%q prefix=%.8q", created.Mode, created.Key)
	}
	// A test key authenticates like any key.
	if rec := jsonRequest(t, r, "GET", "/v1/emails", created.Key, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("test key auth: %d", rec.Code)
	}
	// And lists as test mode.
	rec = jsonRequest(t, r, "GET", "/v1/api-keys", adminToken, nil, nil)
	if !strings.Contains(rec.Body.String(), `"mode":"test"`) {
		t.Fatalf("list does not carry test mode: %s", bodyForLog(rec))
	}

	// Live keys keep the live prefix and mode.
	rec = jsonRequest(t, r, "POST", "/v1/api-keys", adminToken, map[string]any{
		"name": "live one", "scopes": []string{"send"},
	}, nil)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"mode":"live"`) {
		t.Fatalf("live key: %d %s", rec.Code, bodyForLog(rec))
	}
	_ = context.Background
	_ = apikey.Hash
}
