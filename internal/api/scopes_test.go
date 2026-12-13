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

// gate probes an endpoint with an empty JSON body: a key that passes the
// scope gate reaches the handler and fails validation (never 403), a key
// that lacks the scope is stopped by need() with 403 forbidden.
func gate(t *testing.T, r http.Handler, method, path, token string) int {
	t.Helper()
	rec := jsonRequest(t, r, method, path, token, map[string]any{}, nil)
	if rec.Code == http.StatusForbidden && apiKeyErrorCode(t, rec) != "forbidden" {
		t.Fatalf("%s %s: unexpected 403 code in %s", method, path, bodyForLog(rec))
	}
	return rec.Code
}

func mustKey(t *testing.T, d Deps, pid, name string, scopes []apikey.Scope) string {
	t.Helper()
	_, token, err := d.Store.CreateAPIKey(context.Background(), pid, name, scopes, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func projectIDOf(t *testing.T, d Deps, token string) string {
	t.Helper()
	var pid string
	if err := d.DB.QueryRow(context.Background(), `SELECT project_id FROM api_keys WHERE hash = $1`, apikey.Hash(token)).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	return pid
}

// TestGranularScopeKey runs an emails:read-only key through the gates: it
// can list and read emails and nothing else.
func TestGranularScopeKey(t *testing.T) {
	d := deps(testdb.New(t))
	adminToken := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/api-keys", adminToken, map[string]any{
		"name": "reader", "scopes": []string{"emails:read"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create granular key: %d %s", rec.Code, bodyForLog(rec))
	}
	var created struct {
		Key    string   `json:"key"`
		Scopes []string `json:"scopes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if len(created.Scopes) != 1 || created.Scopes[0] != "emails:read" {
		t.Fatalf("created scopes %v", created.Scopes)
	}
	tok := created.Key

	if rec := jsonRequest(t, r, "GET", "/v1/emails", tok, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("emails:read should list emails: %d %s", rec.Code, bodyForLog(rec))
	}
	for _, tc := range []struct{ method, path string }{
		{"POST", "/v1/emails"},
		{"POST", "/v1/emails/batch"},
		{"GET", "/v1/domains"},
		{"POST", "/v1/domains"},
		{"GET", "/v1/settings/retention"},
		{"PATCH", "/v1/settings/retention"},
		{"GET", "/v1/api-keys"},
		{"GET", "/v1/providers"},
		{"GET", "/v1/inbound"},
		{"POST", "/v1/inbound"},
	} {
		if code := gate(t, r, tc.method, tc.path, tok); code != http.StatusForbidden {
			t.Errorf("%s %s with emails:read = %d, want 403", tc.method, tc.path, code)
		}
	}

	// A granular send key passes the send gate (handler then rejects the
	// empty body) but cannot read.
	sendTok := mustKey(t, d, projectIDOf(t, d, adminToken), "granular-sender", []apikey.Scope{apikey.EmailsSend})
	if code := gate(t, r, "POST", "/v1/emails", sendTok); code == http.StatusForbidden {
		t.Errorf("emails:send key blocked from POST /v1/emails")
	}
	if rec := jsonRequest(t, r, "GET", "/v1/emails", sendTok, nil, nil); rec.Code != http.StatusForbidden {
		t.Errorf("emails:send key read emails: %d, want 403", rec.Code)
	}

	// domains:write passes the write gate but not the read gate.
	domTok := mustKey(t, d, projectIDOf(t, d, adminToken), "domain-writer", []apikey.Scope{apikey.DomainsWrite})
	if code := gate(t, r, "POST", "/v1/domains", domTok); code == http.StatusForbidden {
		t.Errorf("domains:write key blocked from POST /v1/domains")
	}
	if rec := jsonRequest(t, r, "GET", "/v1/domains", domTok, nil, nil); rec.Code != http.StatusForbidden {
		t.Errorf("domains:write key listed domains: %d, want 403", rec.Code)
	}
}

// TestLegacyScopeMatrix pins every legacy bundle against the migrated
// routes: rights must be byte-identical to the pre-v1.0 gates.
func TestLegacyScopeMatrix(t *testing.T) {
	d := deps(testdb.New(t))
	adminToken := projectAndKey(t, d)
	r := New(d)

	cases := []struct {
		name   string
		scopes []apikey.Scope
		want   map[string]int // "METHOD path" -> want 403 or not-403 (0 = pass gate)
	}{
		{
			"send only", []apikey.Scope{apikey.Send},
			map[string]int{
				"POST /v1/emails": 0, "GET /v1/emails": 403, "GET /v1/domains": 403,
				"POST /v1/domains": 403, "GET /v1/settings/retention": 403,
				"GET /v1/api-keys": 403, "POST /v1/inbound": 403, "GET /v1/inbound": 403,
			},
		},
		{
			"read only", []apikey.Scope{apikey.Read},
			map[string]int{
				"POST /v1/emails": 403, "GET /v1/emails": 0, "GET /v1/domains": 0,
				"POST /v1/domains": 403, "GET /v1/settings/retention": 403, // was admin-gated
				"GET /v1/api-keys": 403, "GET /v1/inbound-sources": 0,
				"GET /v1/inbound-routes": 403, // was admin-gated, stays admin-gated
				"GET /v1/inbound":        0, "POST /v1/inbound": 403,
			},
		},
		{
			"inbound only", []apikey.Scope{apikey.Inbound},
			map[string]int{
				"POST /v1/inbound": 0,   // passes gate, handler rejects empty body
				"GET /v1/inbound":  403, // reads were read-gated before v1.0
				"GET /v1/emails":   403,
			},
		},
		{
			"admin", []apikey.Scope{apikey.Admin},
			map[string]int{
				"GET /v1/api-keys": 0, "GET /v1/settings/retention": 0,
				"GET /v1/inbound-routes": 0, "POST /v1/domains": 0,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tok := mustKey(t, d, projectIDOf(t, d, adminToken), tc.name, tc.scopes)
			for probe, want := range tc.want {
				method, path, _ := strings.Cut(probe, " ")
				code := gate(t, r, method, path, tok)
				if want == http.StatusForbidden && code != http.StatusForbidden {
					t.Errorf("%s %s = %d, want 403", method, path, code)
				}
				if want == 0 && code == http.StatusForbidden {
					t.Errorf("%s %s = 403, want gate pass", method, path)
				}
			}
		})
	}
	_ = adminToken
}

// TestUnknownScopesRejected: only the documented vocabulary is accepted.
func TestUnknownScopesRejected(t *testing.T) {
	d := deps(testdb.New(t))
	adminToken := projectAndKey(t, d)
	r := New(d)
	for _, scopes := range [][]string{
		{"emails:*"}, {"*"}, {"emails:write"}, {"bogus"},
		{"domains:read", "nope"}, {"EMAILS:READ"}, {"send", "owner"},
	} {
		rec := jsonRequest(t, r, "POST", "/v1/api-keys", adminToken, map[string]any{
			"name": "bad", "scopes": scopes,
		}, nil)
		if rec.Code != http.StatusBadRequest || apiKeyErrorCode(t, rec) != "invalid_request" {
			t.Errorf("scopes %v: %d %s, want 400 invalid_request", scopes, rec.Code, bodyForLog(rec))
		}
	}
}

// TestGranularKeyCannotEscalate: an apikeys:admin key can mint another
// apikeys:admin key but not scopes it does not hold.
func TestGranularKeyCannotEscalate(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	adminToken := projectAndKey(t, d)
	pid := projectIDOf(t, d, adminToken)
	_, mgrTok, err := d.Store.CreateAPIKey(ctx, pid, "key-manager", []apikey.Scope{apikey.ApiKeysAdmin}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/api-keys", mgrTok, map[string]any{
		"name": "peer", "scopes": []string{"apikeys:admin"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("apikeys:admin minting itself: %d %s", rec.Code, bodyForLog(rec))
	}
	for _, scopes := range [][]string{{"admin"}, {"send"}, {"send", "read", "inbound", "admin"}} {
		rec := jsonRequest(t, r, "POST", "/v1/api-keys", mgrTok, map[string]any{
			"name": "escalation", "scopes": scopes,
		}, nil)
		if rec.Code != http.StatusForbidden {
			t.Errorf("apikeys:admin minting %v: %d, want 403", scopes, rec.Code)
		}
	}
	// And through the Resend surface: sending_access/full_access both grant
	// legacy scopes the manager does not hold.
	for _, perm := range []string{"full_access", "sending_access"} {
		rec := jsonRequest(t, r, "POST", "/resend/api-keys", mgrTok, map[string]any{
			"name": "escalation", "permission": perm,
		}, nil)
		if rec.Code != http.StatusForbidden {
			t.Errorf("resend permission %s by apikeys:admin: %d %s, want 403", perm, rec.Code, bodyForLog(rec))
		}
	}
}

// TestResendScopeMappingUnchanged: full_access -> all legacy scopes,
// sending_access -> send only, granted by an admin caller as before.
func TestResendScopeMappingUnchanged(t *testing.T) {
	d := deps(testdb.New(t))
	adminToken := projectAndKey(t, d)
	r := New(d)

	probe := func(perm string) []string {
		rec := jsonRequest(t, r, "POST", "/resend/api-keys", adminToken, map[string]any{
			"name": "compat", "permission": perm,
		}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("resend create %s: %d %s", perm, rec.Code, bodyForLog(rec))
		}
		var created struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
			t.Fatal(err)
		}
		rec = jsonRequest(t, r, "GET", "/v1/api-keys", adminToken, nil, nil)
		var listed struct {
			Data []struct {
				ID     string   `json:"id"`
				Scopes []string `json:"scopes"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
			t.Fatal(err)
		}
		for _, k := range listed.Data {
			if k.ID == created.ID {
				return k.Scopes
			}
		}
		t.Fatalf("created resend key %s not listed", created.ID)
		return nil
	}
	if got := probe("full_access"); len(got) != 4 {
		t.Errorf("full_access scopes = %v, want all four legacy scopes", got)
	}
	if got := probe("sending_access"); len(got) != 1 || got[0] != "send" {
		t.Errorf("sending_access scopes = %v, want [send]", got)
	}
}
