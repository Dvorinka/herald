package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

type domainChainResponse struct {
	ID            string   `json:"id"`
	ProviderID    *string  `json:"provider_id"`
	ProviderChain []string `json:"provider_chain"`
	Status        string   `json:"status"`
}

func createSMTPProviderForChain(t *testing.T, r http.Handler, key, name string) string {
	t.Helper()
	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": name, "type": "smtp", "host": "127.0.0.1", "port": 2525, "security": "none",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create provider %s: %d %s", name, rec.Code, rec.Body)
	}
	var out providerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.ID
}

func patchDomainChain(t *testing.T, r http.Handler, key, domainID string, body map[string]any) domainChainResponse {
	t.Helper()
	rec := jsonRequest(t, r, "PATCH", "/v1/domains/"+domainID, key, body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch domain %v: %d %s", body, rec.Code, rec.Body)
	}
	var out domainChainResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.ProviderChain == nil {
		t.Fatalf("patch domain %v: provider_chain missing/null in %s", body, rec.Body)
	}
	return out
}

func TestDomainProviderChain(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	p1 := createSMTPProviderForChain(t, r, key, "chain one")
	p2 := createSMTPProviderForChain(t, r, key, "chain two")
	p3 := createSMTPProviderForChain(t, r, key, "chain three")

	rec := jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": "chain.example.com"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create domain: %d %s", rec.Code, rec.Body)
	}
	var dom domainChainResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &dom); err != nil {
		t.Fatal(err)
	}
	if len(dom.ProviderChain) != 0 {
		t.Fatalf("new domain chain=%v, want empty", dom.ProviderChain)
	}
	id := dom.ID

	// Duplicates drop, order preserved, first entry becomes the primary.
	out := patchDomainChain(t, r, key, id, map[string]any{
		"provider_chain": []string{p2, p1, p2, p3, p1},
	})
	if !reflect.DeepEqual(out.ProviderChain, []string{p2, p1, p3}) {
		t.Fatalf("chain=%v, want [%s %s %s]", out.ProviderChain, p2, p1, p3)
	}
	if out.ProviderID == nil || *out.ProviderID != p2 {
		t.Fatalf("provider_id=%v, want primary %s", out.ProviderID, p2)
	}

	// Unknown ids, over-long chains, and non-array values are 400s.
	for _, body := range []map[string]any{
		{"provider_chain": []string{p1, "pv_doesnotexist"}},
		{"provider_chain": []string{p1, p2, p3, p1, p2, p3}},
		{"provider_chain": "pv_nope"},
		{"provider_chain": []string{""}},
	} {
		rec := jsonRequest(t, r, "PATCH", "/v1/domains/"+id, key, body, nil)
		if rec.Code != http.StatusBadRequest || apiKeyErrorCode(t, rec) != "invalid_provider_chain" {
			t.Fatalf("patch %v: %d %s, want 400 invalid_provider_chain", body, rec.Code, rec.Body)
		}
	}

	// A provider named only in the chain is still in use.
	rec = jsonRequest(t, r, "DELETE", "/v1/providers/"+p3, key, nil, nil)
	if rec.Code != http.StatusConflict || apiKeyErrorCode(t, rec) != "provider_in_use" {
		t.Fatalf("delete chain provider: %d %s, want 409 provider_in_use", rec.Code, rec.Body)
	}

	// Both fields together must agree on the primary.
	rec = jsonRequest(t, r, "PATCH", "/v1/domains/"+id, key, map[string]any{
		"provider_id": p3, "provider_chain": []string{p1, p2},
	}, nil)
	if rec.Code != http.StatusBadRequest || apiKeyErrorCode(t, rec) != "invalid_provider_chain" {
		t.Fatalf("conflicting provider_id+chain: %d %s", rec.Code, rec.Body)
	}
	out = patchDomainChain(t, r, key, id, map[string]any{
		"provider_id": p1, "provider_chain": []string{p1, p2},
	})
	if !reflect.DeepEqual(out.ProviderChain, []string{p1, p2}) || out.ProviderID == nil || *out.ProviderID != p1 {
		t.Fatalf("agreeing provider_id+chain: %+v", out)
	}

	// A lone provider_id change clears the chain.
	out = patchDomainChain(t, r, key, id, map[string]any{"provider_id": p3})
	if len(out.ProviderChain) != 0 || out.ProviderID == nil || *out.ProviderID != p3 {
		t.Fatalf("lone provider_id: %+v, want chain cleared, provider %s", out, p3)
	}

	// Clearing provider_id while selecting a chain conflicts; clearing
	// the chain alone keeps the primary selection.
	rec = jsonRequest(t, r, "PATCH", "/v1/domains/"+id, key, map[string]any{
		"provider_id": nil, "provider_chain": []string{p1},
	}, nil)
	if rec.Code != http.StatusBadRequest || apiKeyErrorCode(t, rec) != "invalid_provider_chain" {
		t.Fatalf("clear+chain: %d %s", rec.Code, rec.Body)
	}
	out = patchDomainChain(t, r, key, id, map[string]any{"provider_chain": []string{p1, p2, p3}})
	out = patchDomainChain(t, r, key, id, map[string]any{"provider_chain": []string{}})
	if len(out.ProviderChain) != 0 || out.ProviderID == nil || *out.ProviderID != p1 {
		t.Fatalf("cleared chain: %+v, want empty chain keeping provider %s", out, p1)
	}

	// Create accepts a chain too, validated the same way.
	rec = jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{
		"name": "created-chain.example.com", "provider_chain": []string{p2, p3},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create with chain: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dom); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(dom.ProviderChain, []string{p2, p3}) || dom.ProviderID == nil || *dom.ProviderID != p2 {
		t.Fatalf("created domain: %+v", dom)
	}
	rec = jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{
		"name": "created-bad-chain.example.com", "provider_chain": []string{"pv_doesnotexist"},
	}, nil)
	if rec.Code != http.StatusBadRequest || apiKeyErrorCode(t, rec) != "invalid_provider_chain" {
		t.Fatalf("create with unknown chain provider: %d %s", rec.Code, rec.Body)
	}
}
