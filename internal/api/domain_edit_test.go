package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestPatchDomainSwitches(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": "switch.example.com"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create domain: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID        string `json:"id"`
		Sending   bool   `json:"sending"`
		Receiving bool   `json:"receiving"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !created.Sending || !created.Receiving {
		t.Fatalf("created switches = sending %v receiving %v, want both true", created.Sending, created.Receiving)
	}
	path := "/v1/domains/" + created.ID

	// Partial patch: receiving off, sending kept.
	rec = jsonRequest(t, r, "PATCH", path, key, map[string]any{"receiving": false}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch receiving off: %d %s", rec.Code, rec.Body)
	}
	var patched struct {
		Sending   bool `json:"sending"`
		Receiving bool `json:"receiving"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if !patched.Sending || patched.Receiving {
		t.Fatalf("patched switches = sending %v receiving %v, want true/false", patched.Sending, patched.Receiving)
	}

	// Both off after merge is refused and leaves the stored row unchanged.
	rec = jsonRequest(t, r, "PATCH", path, key, map[string]any{"sending": false}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("patch both off: %d %s", rec.Code, rec.Body)
	}
	var errBody struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatal(err)
	}
	if errBody.Error.Code != "invalid_domain_switches" {
		t.Fatalf("both-off code = %q, want invalid_domain_switches", errBody.Error.Code)
	}

	// Empty body is refused.
	rec = jsonRequest(t, r, "PATCH", path, key, map[string]any{}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("patch empty: %d %s", rec.Code, rec.Body)
	}

	// Unknown id is 404.
	rec = jsonRequest(t, r, "PATCH", "/v1/domains/dom_unknown", key, map[string]any{"sending": true}, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("patch unknown: %d %s", rec.Code, rec.Body)
	}

	// Restore receiving on and confirm the list reflects the stored row.
	rec = jsonRequest(t, r, "PATCH", path, key, map[string]any{"receiving": true}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch receiving on: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/domains", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list domains: %d %s", rec.Code, rec.Body)
	}
	var listed struct {
		Data []struct {
			ID        string `json:"id"`
			Sending   bool   `json:"sending"`
			Receiving bool   `json:"receiving"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, dom := range listed.Data {
		if dom.ID == created.ID {
			found = true
			if !dom.Sending || !dom.Receiving {
				t.Fatalf("listed switches = sending %v receiving %v, want both true", dom.Sending, dom.Receiving)
			}
		}
	}
	if !found {
		t.Fatalf("created domain missing from list")
	}
}
