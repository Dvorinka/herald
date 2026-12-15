package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestCloudProviderValidationAndOpacity(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	create := func(body map[string]any) (providerResponse, *httptest.ResponseRecorder) {
		rec := jsonRequest(t, r, "POST", "/v1/providers", key, body, nil)
		var out providerResponse
		if rec.Code == http.StatusCreated {
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
		}
		return out, rec
	}

	// gmail / msgraph need a static access token.
	if _, rec := create(map[string]any{"name": "g", "type": "gmail"}); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "access_token") {
		t.Fatalf("gmail without access_token: %d %s", rec.Code, rec.Body)
	}
	gmail, rec := create(map[string]any{"name": "g", "type": "gmail", "access_token": "ya29.secret-token"})
	if rec.Code != http.StatusCreated || gmail.Type != "gmail" || !gmail.CredentialsSet {
		t.Fatalf("create gmail: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "ya29.secret-token") {
		t.Fatalf("gmail create response leaks token: %s", rec.Body)
	}
	msgraph, rec := create(map[string]any{"name": "m", "type": "msgraph", "access_token": "graph-token", "user_id": "user@example.com"})
	if rec.Code != http.StatusCreated || msgraph.Type != "msgraph" {
		t.Fatalf("create msgraph: %d %s", rec.Code, rec.Body)
	}

	// acs needs the account key and the resource endpoint as host.
	if _, rec := create(map[string]any{"name": "a", "type": "acs", "access_key": "acs-key"}); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "host") {
		t.Fatalf("acs without host: %d %s", rec.Code, rec.Body)
	}
	acs, rec := create(map[string]any{"name": "a", "type": "acs", "access_key": "acs-key", "host": "https://res.communication.azure.com"})
	if rec.Code != http.StatusCreated || acs.Type != "acs" {
		t.Fatalf("create acs: %d %s", rec.Code, rec.Body)
	}

	// mailersend needs an api key.
	if _, rec := create(map[string]any{"name": "ms", "type": "mailersend"}); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "api_key") {
		t.Fatalf("mailersend without api_key: %d %s", rec.Code, rec.Body)
	}
	ms, rec := create(map[string]any{"name": "ms", "type": "mailersend", "api_key": "mlsn-key"})
	if rec.Code != http.StatusCreated || ms.Type != "mailersend" {
		t.Fatalf("create mailersend: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "mlsn-key") || strings.Contains(rec.Body.String(), "graph-token") || strings.Contains(rec.Body.String(), "acs-key") {
		t.Fatalf("create response leaks a credential: %s", rec.Body)
	}
}

func TestPlivoSenderValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	// Alphanumeric Sender IDs are not Plivo numbers.
	rec := jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "plivo", "kind": "plivo", "from_number": "INVICO",
		"credentials": map[string]any{"account_sid": "MA123", "auth_token": "plivo-token"},
	}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "E.164") {
		t.Fatalf("plivo alphanumeric from: %d %s", rec.Code, rec.Body)
	}
	// Missing credentials are refused.
	rec = jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "plivo", "kind": "plivo", "from_number": "+15551234567",
	}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "account_sid") {
		t.Fatalf("plivo without credentials: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "plivo", "kind": "plivo", "from_number": "+15551234567",
		"credentials": map[string]any{"account_sid": "MA123", "auth_token": "plivo-token"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create plivo sender: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "plivo-token") {
		t.Fatalf("plivo create response leaks auth token: %s", rec.Body)
	}
	var out smsSenderResp
	decodeSMS(t, rec, &out)
	if out.Kind != "plivo" || !out.CredentialsSet {
		t.Fatalf("created plivo sender: %+v", out)
	}
}
