package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestDomainCarriesDKIMFacts(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	d := deps(pool)
	d.OutboundProvider = "smtp"
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": "dkim.example.com", "provider": "smtp"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create smtp domain: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID             string  `json:"id"`
		DKIMSelector   *string `json:"dkim_selector"`
		DKIMPublicKey  *string `json:"dkim_public_key"`
		RecordsRequire int     `json:"records_required"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.DKIMSelector == nil || *created.DKIMSelector != "herald" {
		t.Fatalf("dkim_selector = %v, want herald", created.DKIMSelector)
	}
	if created.DKIMPublicKey == nil || *created.DKIMPublicKey == "" {
		t.Fatalf("dkim_public_key empty, want stored public key")
	}
	var storedPub *string
	if err := pool.QueryRow(ctx, `SELECT dkim_public_key FROM domains WHERE id = $1`, created.ID).Scan(&storedPub); err != nil {
		t.Fatal(err)
	}
	if storedPub == nil || *storedPub != *created.DKIMPublicKey {
		t.Fatalf("exposed key does not match stored key")
	}
	// List read carries the same facts.
	rec = jsonRequest(t, r, "GET", "/v1/domains", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list domains: %d %s", rec.Code, rec.Body)
	}
	var listed struct {
		Data []struct {
			ID            string  `json:"id"`
			DKIMSelector  *string `json:"dkim_selector"`
			DKIMPublicKey *string `json:"dkim_public_key"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, dom := range listed.Data {
		if dom.ID == created.ID {
			found = true
			if dom.DKIMSelector == nil || *dom.DKIMSelector != "herald" || dom.DKIMPublicKey == nil {
				t.Fatalf("list dkim facts = %+v", dom)
			}
		}
	}
	if !found {
		t.Fatalf("created domain missing from list")
	}

	// SES domains: provider-managed signing, both facts null.
	d.OutboundProvider = "ses"
	r = New(d)
	rec = jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": "sesdkim.example.com", "provider": "ses"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create ses domain: %d %s", rec.Code, rec.Body)
	}
	var sesDom struct {
		DKIMSelector  *string `json:"dkim_selector"`
		DKIMPublicKey *string `json:"dkim_public_key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sesDom); err != nil {
		t.Fatal(err)
	}
	if sesDom.DKIMSelector != nil || sesDom.DKIMPublicKey != nil {
		t.Fatalf("ses dkim facts = selector %v public %v, want both null", sesDom.DKIMSelector, sesDom.DKIMPublicKey)
	}
}
