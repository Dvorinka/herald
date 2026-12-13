package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type healthHistoryBody struct {
	Data []struct {
		ID              string    `json:"id"`
		DomainID        string    `json:"domain_id"`
		CheckedAt       time.Time `json:"checked_at"`
		DNSDrift        bool      `json:"dns_drift"`
		RecordsFound    *int      `json:"records_found"`
		RecordsRequired int       `json:"records_required"`
		Blocklisted     []string  `json:"blocklisted"`
	} `json:"data"`
	NextCursor *string `json:"next_cursor"`
}

func TestDomainHealthHistoryAPI(t *testing.T) {
	d := deps(testdb.New(t))
	d.OutboundProvider = "ses"
	d.LookupTXT = missingTXT
	ctx := context.Background()
	proj, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	senderProj, _, sendKey, err := d.Store.CreateProject(ctx, "sender", "Sender", []apikey.Scope{apikey.Send})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": "history.example.com", "provider": "ses"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create domain: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/v1/domains/%s/health-history", created.ID)

	// Empty history is an empty list, not an error.
	rec = jsonRequest(t, r, "GET", path, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty history: %d %s", rec.Code, rec.Body)
	}
	var empty healthHistoryBody
	if err := json.Unmarshal(rec.Body.Bytes(), &empty); err != nil {
		t.Fatal(err)
	}
	if len(empty.Data) != 0 || empty.NextCursor != nil {
		t.Fatalf("empty history = %+v, want [] with null cursor", empty)
	}

	// Seed three snapshots: healthy, drifted, recovered-but-blocklisted.
	at := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	two, one := 2, 1
	for _, snap := range []store.DomainHealthCheck{
		{ProjectID: proj.ID, DomainID: created.ID, CheckedAt: at, RecordsFound: &two, RecordsRequired: 2, Blocklisted: []string{}},
		{ProjectID: proj.ID, DomainID: created.ID, CheckedAt: at.Add(24 * time.Hour), DNSDrift: true, RecordsFound: &one, RecordsRequired: 2, Blocklisted: []string{}},
		{ProjectID: proj.ID, DomainID: created.ID, CheckedAt: at.Add(48 * time.Hour), RecordsRequired: 2, Blocklisted: []string{"zen.spamhaus.org"}},
	} {
		if _, err := d.Store.RecordDomainHealthCheck(ctx, snap); err != nil {
			t.Fatal(err)
		}
	}

	rec = jsonRequest(t, r, "GET", path, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("history: %d %s", rec.Code, rec.Body)
	}
	var body healthHistoryBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Data) != 3 {
		t.Fatalf("history rows = %d, want 3: %s", len(body.Data), rec.Body)
	}
	// Newest first: the partial (failed DNS lookup) snapshot leads.
	if body.Data[0].RecordsFound != nil || body.Data[0].DNSDrift || len(body.Data[0].Blocklisted) != 1 {
		t.Fatalf("newest snapshot = %+v, want null found, no drift, listed", body.Data[0])
	}
	if !body.Data[1].DNSDrift || body.Data[1].RecordsFound == nil || *body.Data[1].RecordsFound != 1 {
		t.Fatalf("drift snapshot = %+v, want drift 1/2", body.Data[1])
	}
	if body.Data[2].DomainID != created.ID || body.Data[2].RecordsRequired != 2 {
		t.Fatalf("oldest snapshot = %+v", body.Data[2])
	}
	if body.NextCursor != nil {
		t.Fatalf("next_cursor = %v, want null on the only page", *body.NextCursor)
	}

	// Paging with limit/cursor.
	rec = jsonRequest(t, r, "GET", path+"?limit=2", key, nil, nil)
	var page1 healthHistoryBody
	if err := json.Unmarshal(rec.Body.Bytes(), &page1); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || len(page1.Data) != 2 || page1.NextCursor == nil {
		t.Fatalf("page1: %d %+v", rec.Code, page1)
	}
	rec = jsonRequest(t, r, "GET", path+"?limit=2&cursor="+*page1.NextCursor, key, nil, nil)
	var page2 healthHistoryBody
	if err := json.Unmarshal(rec.Body.Bytes(), &page2); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || len(page2.Data) != 1 || page2.Data[0].ID != body.Data[2].ID || page2.NextCursor != nil {
		t.Fatalf("page2: %d %+v", rec.Code, page2)
	}

	// Foreign and unknown domains are 404s; a send-only key is forbidden.
	if rec := jsonRequest(t, r, "GET", "/v1/domains/dom_unknown/health-history", key, nil, nil); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "not_found") {
		t.Fatalf("unknown domain: %d %s, want 404 not_found", rec.Code, rec.Body)
	}
	foreignPub := "foreign-public-key"
	foreign, err := d.Store.CreateDomain(ctx, senderProj.ID, "foreign.example.com", nil, nil, nil, []byte("sealed"), &foreignPub)
	if err != nil {
		t.Fatal(err)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/domains/"+foreign.ID+"/health-history", key, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign domain: %d %s, want 404", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "GET", path, sendKey, nil, nil); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "forbidden") {
		t.Fatalf("send-scope read: %d %s, want 403 forbidden", rec.Code, rec.Body)
	}
}
