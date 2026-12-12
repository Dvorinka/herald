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

type inboundAddressBody struct {
	ID        string `json:"id"`
	Address   string `json:"address"`
	CreatedAt string `json:"created_at"`
}

func TestInboundAddressCRUDAndMatching(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	proj, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	pub := "public-key"
	if _, err := d.Store.CreateDomain(ctx, proj.ID, "example.com", nil, nil, nil, []byte("sealed"), &pub); err != nil {
		t.Fatal(err)
	}
	r := New(d)

	create := func(address string) inboundAddressBody {
		t.Helper()
		rec := jsonRequest(t, r, "POST", "/v1/inbound-addresses", key, map[string]any{"address": address}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create %q: %d %s", address, rec.Code, rec.Body)
		}
		var body inboundAddressBody
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("create response json: %v", err)
		}
		return body
	}

	// Exact form normalizes to lowercase.
	invoices := create("Invoices@Example.COM")
	if !strings.HasPrefix(invoices.ID, "in_a_") || invoices.Address != "invoices@example.com" {
		t.Fatalf("exact inbound address %+v", invoices)
	}
	// Wildcard and plus-addressing base forms.
	wildcard := create("*@example.com")
	if wildcard.Address != "*@example.com" {
		t.Fatalf("wildcard %+v", wildcard)
	}
	base := create("support@example.com")
	if base.Address != "support@example.com" {
		t.Fatalf("plus base %+v", base)
	}

	// Duplicate answers 409 inbound_address_exists.
	rec := jsonRequest(t, r, "POST", "/v1/inbound-addresses", key, map[string]any{"address": "INVOICES@example.com"}, nil)
	var dup errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &dup); err != nil {
		t.Fatalf("duplicate response json: %v", err)
	}
	if rec.Code != http.StatusConflict || dup.Error.Code != "inbound_address_exists" {
		t.Fatalf("duplicate: %d %s", rec.Code, rec.Body)
	}

	// Unknown (non-receiving) domain, display names, bare domains and
	// overlong values all answer 400 invalid_request.
	for _, bad := range []string{
		"invoices@other.example",
		"Ada <ada@example.com>",
		"example.com",
		"*@",
		strings.Repeat("a", 321) + "@example.com",
	} {
		rec = jsonRequest(t, r, "POST", "/v1/inbound-addresses", key, map[string]any{"address": bad}, nil)
		var eb errorBody
		if err := json.Unmarshal(rec.Body.Bytes(), &eb); err != nil {
			t.Fatalf("invalid %q response json: %v", bad, err)
		}
		if rec.Code != http.StatusBadRequest || eb.Error.Code != "invalid_request" {
			t.Fatalf("invalid %q: %d %s", bad, rec.Code, rec.Body)
		}
	}

	// List is newest first; get returns one row.
	rec = jsonRequest(t, r, "GET", "/v1/inbound-addresses", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Data []inboundAddressBody `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("list response json: %v", err)
	}
	if len(list.Data) != 3 || list.Data[0].ID != base.ID || list.Data[1].ID != wildcard.ID || list.Data[2].ID != invoices.ID {
		t.Fatalf("list order %+v", list.Data)
	}
	rec = jsonRequest(t, r, "GET", "/v1/inbound-addresses/"+invoices.ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/inbound-addresses/in_a_unknown", key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get unknown: %d %s", rec.Code, rec.Body)
	}

	// A read-only key can list but not create.
	_, readerToken, err := d.Store.CreateAPIKey(ctx, proj.ID, "reader", []apikey.Scope{apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatalf("create read key: %v", err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/inbound-addresses", readerToken, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("reader list: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/inbound-addresses", readerToken, map[string]any{"address": "new@example.com"}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("reader create: %d %s", rec.Code, rec.Body)
	}

	// Matching precedence via the store: exact beats wildcard, a plus tag
	// matches its registered base, anything else on the domain falls to
	// the wildcard, and another domain does not match.
	match := func(recipient string) (string, bool) {
		t.Helper()
		a, ok, err := d.Store.MatchInboundAddress(ctx, proj.ID, recipient)
		if err != nil {
			t.Fatalf("match %q: %v", recipient, err)
		}
		return a.ID, ok
	}
	if id, ok := match("invoices@example.com"); !ok || id != invoices.ID {
		t.Fatalf("exact match: %q %v (want invoices)", id, ok)
	}
	if id, ok := match("SUPPORT+ticket-42@EXAMPLE.COM"); !ok || id != base.ID {
		t.Fatalf("plus match: %q %v (want support base)", id, ok)
	}
	if id, ok := match("anyone@example.com"); !ok || id != wildcard.ID {
		t.Fatalf("wildcard match: %q %v (want wildcard)", id, ok)
	}
	if _, ok := match("invoices@other.example"); ok {
		t.Fatal("unmatched recipient matched")
	}

	// Delete answers 204, then the row is gone.
	rec = jsonRequest(t, r, "DELETE", "/v1/inbound-addresses/"+wildcard.ID, key, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/inbound-addresses/"+wildcard.ID, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted: %d %s", rec.Code, rec.Body)
	}
	if _, ok := match("anyone@example.com"); ok {
		t.Fatal("deleted wildcard still matches")
	}
}
