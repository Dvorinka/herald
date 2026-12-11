package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type providerResponse struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Type           string  `json:"type"`
	Region         *string `json:"region"`
	Host           *string `json:"host"`
	Port           *int    `json:"port"`
	Security       *string `json:"security"`
	CredentialsSet bool    `json:"credentials_set"`
}

func createSMTPProvider(t *testing.T, r http.Handler, key string) providerResponse {
	t.Helper()
	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "local relay", "type": "smtp", "host": "127.0.0.1", "port": 2525,
		"username": "relayuser", "password": "relay-secret-pw", "security": "none",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create smtp provider: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "relay-secret-pw") || strings.Contains(rec.Body.String(), "relayuser") {
		t.Fatalf("create provider response exposes credentials: %s", rec.Body)
	}
	var out providerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.ID == "" || out.Type != "smtp" || !out.CredentialsSet || out.Port == nil || *out.Port != 2525 {
		t.Fatalf("created provider: %+v", out)
	}
	return out
}

func TestProviderCredentialsAreEncryptedAndWriteOnly(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	created := createSMTPProvider(t, r, key)

	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "local relay", "type": "smtp", "host": "127.0.0.1",
	}, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "provider_exists") {
		t.Fatalf("duplicate provider name: %d %s", rec.Code, rec.Body)
	}

	rec = jsonRequest(t, r, "GET", "/v1/providers", key, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "relay-secret-pw") || strings.Contains(rec.Body.String(), "relayuser") {
		t.Fatalf("list providers exposes credentials or failed: %d %s", rec.Code, rec.Body)
	}

	// The stored blob decrypts to the submitted credentials and is not plaintext.
	ctx := context.Background()
	var sealed []byte
	if err := d.DB.QueryRow(ctx, `SELECT credentials_encrypted FROM providers WHERE id = $1`, created.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sealed), "relay-secret-pw") {
		t.Fatal("provider credentials are stored in plaintext")
	}
	plain, err := secret.Open(secret.Key{}, sealed)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := store.UnmarshalProviderCredentials(plain)
	if err != nil || creds.Username != "relayuser" || creds.Password != "relay-secret-pw" {
		t.Fatalf("stored credentials = %+v, %v", creds, err)
	}

	// Partial update replaces only the password; the username survives.
	rec = jsonRequest(t, r, "PATCH", "/v1/providers/"+created.ID, key, map[string]any{"password": "rotated-pw"}, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "rotated-pw") {
		t.Fatalf("patch provider: %d %s", rec.Code, rec.Body)
	}
	if err := d.DB.QueryRow(ctx, `SELECT credentials_encrypted FROM providers WHERE id = $1`, created.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	plain, _ = secret.Open(secret.Key{}, sealed)
	creds, _ = store.UnmarshalProviderCredentials(plain)
	if creds.Username != "relayuser" || creds.Password != "rotated-pw" {
		t.Fatalf("after patch credentials = %+v", creds)
	}

	// The type cannot change under the same id.
	rec = jsonRequest(t, r, "PATCH", "/v1/providers/"+created.ID, key, map[string]any{"type": "ses"}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("type change: %d %s", rec.Code, rec.Body)
	}

	// Clearing both credential fields reports no credentials set.
	rec = jsonRequest(t, r, "PATCH", "/v1/providers/"+created.ID, key, map[string]any{"username": "", "password": ""}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear credentials: %d %s", rec.Code, rec.Body)
	}
	var cleared providerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &cleared); err != nil || cleared.CredentialsSet {
		t.Fatalf("cleared provider %+v, %v", cleared, err)
	}
}

func TestProviderValidationAndScopes(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "aws", "type": "ses", "region": "eu-west-1", "access_key_id": "AKIAEXAMPLE",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("ses provider without secret: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "relay", "type": "smtp",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("smtp provider without host: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "relay", "type": "pigeon", "host": "127.0.0.1",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown provider type: %d %s", rec.Code, rec.Body)
	}

	ctx := context.Background()
	_, _, sendKey, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Send})
	if err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "POST", "/v1/providers", sendKey, map[string]any{
		"name": "relay", "type": "smtp", "host": "127.0.0.1",
	}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("send-scoped provider create: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/providers", sendKey, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("send-scoped provider list: %d %s", rec.Code, rec.Body)
	}
}

func TestDomainSelectsProviderRow(t *testing.T) {
	d := deps(testdb.New(t)) // instance provider is smtp
	key := projectAndKey(t, d)
	r := New(d)
	ctx := context.Background()

	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "aws ses", "type": "ses", "region": "eu-west-1",
		"access_key_id": "AKIAEXAMPLE", "secret_access_key": "ses-secret-value",
	}, nil)
	if rec.Code != http.StatusCreated || strings.Contains(rec.Body.String(), "ses-secret-value") || strings.Contains(rec.Body.String(), "AKIAEXAMPLE") {
		t.Fatalf("create ses provider: %d %s", rec.Code, rec.Body)
	}
	var sesProvider providerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &sesProvider); err != nil {
		t.Fatal(err)
	}

	// A domain may select the ses row even though the instance default is smtp.
	rec = jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{
		"name": "sesdom.example.com", "provider_id": sesProvider.ID,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create domain with provider_id: %d %s", rec.Code, rec.Body)
	}
	var domain struct {
		ID              string  `json:"id"`
		Provider        *string `json:"provider"`
		ProviderID      *string `json:"provider_id"`
		Status          string  `json:"status"`
		RecordsRequired int     `json:"records_required"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &domain); err != nil {
		t.Fatal(err)
	}
	if domain.Provider == nil || *domain.Provider != "ses" || domain.ProviderID == nil || *domain.ProviderID != sesProvider.ID || domain.RecordsRequired != 1 {
		t.Fatalf("domain with provider row: %+v", domain)
	}
	var privateKey []byte
	if err := d.DB.QueryRow(ctx, `SELECT dkim_private_encrypted FROM domains WHERE id = $1`, domain.ID).Scan(&privateKey); err != nil {
		t.Fatal(err)
	}
	if privateKey != nil {
		t.Fatal("ses-selected domain stored herald key material")
	}

	rec = jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{
		"name": "mismatch.example.com", "provider": "smtp", "provider_id": sesProvider.ID,
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "provider_mismatch") {
		t.Fatalf("provider string disagreeing with row: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{
		"name": "missing.example.com", "provider_id": "pv_doesnotexist",
	}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_provider_id") {
		t.Fatalf("unknown provider_id: %d %s", rec.Code, rec.Body)
	}

	rec = jsonRequest(t, r, "DELETE", "/v1/providers/"+sesProvider.ID, key, nil, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "provider_in_use") {
		t.Fatalf("delete provider in use: %d %s", rec.Code, rec.Body)
	}

	// Clearing the selection falls back to the instance (smtp) provider and,
	// because the domain had no herald DKIM key, generates one.
	rec = jsonRequest(t, r, "PATCH", "/v1/domains/"+domain.ID, key, map[string]any{"provider_id": nil}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear domain provider: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &domain); err != nil {
		t.Fatal(err)
	}
	if domain.Provider == nil || *domain.Provider != "smtp" || domain.ProviderID != nil || domain.Status != "pending" {
		t.Fatalf("domain after clearing selection: %+v", domain)
	}
	if err := d.DB.QueryRow(ctx, `SELECT dkim_private_encrypted FROM domains WHERE id = $1`, domain.ID).Scan(&privateKey); err != nil {
		t.Fatal(err)
	}
	if len(privateKey) == 0 {
		t.Fatal("switching to smtp did not generate a DKIM key")
	}

	rec = jsonRequest(t, r, "DELETE", "/v1/providers/"+sesProvider.ID, key, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete freed provider: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/providers/"+sesProvider.ID, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted provider: %d %s", rec.Code, rec.Body)
	}
}
