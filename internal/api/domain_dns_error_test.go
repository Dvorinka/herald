package api

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

// A resolver failure is not a missing record (ui.md 3.1): records report
// state "error", and verify persists no status change — it must neither
// fail a domain whose DNS simply could not be read nor verify one sight
// unseen. A not-found answer stays "missing" and verifies to failing.
func TestDomainDNSLookupErrorIsNotMissing(t *testing.T) {
	d := deps(testdb.New(t))
	lookupErr := error(nil)
	d.LookupTXT = func(context.Context, string) ([]string, error) {
		if lookupErr != nil {
			return nil, lookupErr
		}
		return nil, &net.DNSError{IsNotFound: true}
	}
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": "outage.example.com"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create domain: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	states := func() []string {
		rec := jsonRequest(t, r, "GET", "/v1/domains/"+created.ID+"/records", key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("records: %d %s", rec.Code, rec.Body)
		}
		var out struct {
			Records []struct {
				State string `json:"state"`
			} `json:"records"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		states := []string{}
		for _, rec := range out.Records {
			states = append(states, rec.State)
		}
		return states
	}

	// Resolver down: every record is "error", and verify changes nothing.
	lookupErr = errors.New("resolver unreachable")
	for _, s := range states() {
		if s != "error" {
			t.Fatalf("lookup failure state = %q, want error", s)
		}
	}
	rec = jsonRequest(t, r, "POST", "/v1/domains/"+created.ID+"/verify", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("verify during outage: %d %s", rec.Code, rec.Body)
	}
	var status string
	if err := d.DB.QueryRow(context.Background(), `SELECT status FROM domains WHERE id = $1`, created.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status == "failing" || status == "verified" {
		t.Fatalf("verify during outage persisted status %q", status)
	}

	// Not found: "missing" again, and verify marks failing as before.
	lookupErr = nil
	for _, s := range states() {
		if s != "missing" {
			t.Fatalf("not-found state = %q, want missing", s)
		}
	}
	rec = jsonRequest(t, r, "POST", "/v1/domains/"+created.ID+"/verify", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("verify missing: %d %s", rec.Code, rec.Body)
	}
	if err := d.DB.QueryRow(context.Background(), `SELECT status FROM domains WHERE id = $1`, created.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "failing" {
		t.Fatalf("verify with records missing: status %q, want failing", status)
	}
}
