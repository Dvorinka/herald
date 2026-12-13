package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestSESv2ProviderValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{"name": "sv2", "type": "sesv2"}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "region") {
		t.Fatalf("sesv2 without credentials: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "sv2 main", "type": "sesv2", "region": "eu-west-1",
		"access_key_id": "AKIDTEST", "secret_access_key": "topsecret", "host": "https://email.eu-west-1.amazonaws.com",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create sesv2 provider: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "topsecret") || strings.Contains(rec.Body.String(), "AKIDTEST") {
		t.Fatalf("create response exposes credentials: %s", rec.Body)
	}
	var created providerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Type != "sesv2" || !created.CredentialsSet {
		t.Fatalf("created sesv2 provider: %+v", created)
	}
	rec = jsonRequest(t, r, "GET", "/v1/providers/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "topsecret") {
		t.Fatalf("get sesv2 provider leaks credentials: %d %s", rec.Code, rec.Body)
	}
	// A domain on a sesv2 provider row takes the SES-managed DKIM path.
	rec = jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": "sesv2.example.com", "provider_id": created.ID}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create sesv2 domain: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), `"dkim_public_key":null`) == false && strings.Contains(rec.Body.String(), "dkim_public_key") {
		// sesv2 is provider-managed DKIM: no herald key is issued.
		var dom map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &dom)
		if dom["dkim_public_key"] != nil {
			t.Fatalf("sesv2 domain carries a herald DKIM key: %s", rec.Body)
		}
	}
}
