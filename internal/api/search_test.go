package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestSearchProjectGroupsMatches(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	d := deps(pool)
	d.OutboundProvider = "smtp"
	key := projectAndKey(t, d)
	var projectID string
	if err := pool.QueryRow(ctx, `SELECT id FROM projects LIMIT 1`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	r := New(d)

	// One hit per group for the needle "jordanneedle".
	if rec := jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": "jordanneedle.example.com", "provider": "smtp"}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create domain: %d %s", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "billing@example.com", "to": []string{"jordanneedle@example.com"}, "subject": "hello", "text": "body",
	}, nil); rec.Code != http.StatusAccepted && rec.Code != http.StatusCreated {
		t.Fatalf("send email: %d %s", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/suppressions", key, map[string]any{"address": "jordanneedle@example.com", "reason": "search test"}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create suppression: %d %s", rec.Code, rec.Body)
	}
	raw := []byte("From: jordanneedle@example.com\r\nTo: b@example.com\r\nSubject: hi\r\n\r\nbody\r\n")
	sha := sha256.Sum256(raw)
	stored, _, err := d.Store.StoreInboundRaw(ctx, projectID, "push", []string{"b@example.com"}, raw, sha[:], sha[:], nil)
	if err != nil {
		t.Fatal(err)
	}
	// Parsed fields are filled by the async parser; set the sender column
	// directly so the search predicate has its stored value to match.
	if _, err := pool.Exec(ctx, `UPDATE inbound_messages SET mail_from=$2 WHERE id=$1`, stored.ID, "jordanneedle@example.com"); err != nil {
		t.Fatal(err)
	}

	rec := jsonRequest(t, r, "GET", "/v1/search?q=jordanneedle", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("search: %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Emails []struct {
			ID string `json:"id"`
		} `json:"emails"`
		Inbound []struct {
			ID string `json:"id"`
		} `json:"inbound"`
		Suppressions []struct {
			ID string `json:"id"`
		} `json:"suppressions"`
		Domains []struct {
			Name string `json:"name"`
		} `json:"domains"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Emails) != 1 || len(out.Inbound) != 1 || len(out.Suppressions) != 1 || len(out.Domains) != 1 {
		t.Fatalf("want one hit per group, got %+v", out)
	}
	if out.Domains[0].Name != "jordanneedle.example.com" {
		t.Fatalf("domain hit = %+v", out.Domains[0])
	}

	// `%` is literal on the inbound side: no group may match a bare percent.
	rec = jsonRequest(t, r, "GET", "/v1/search?q="+url.QueryEscape("%"), key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("search %%: %d %s", rec.Code, rec.Body)
	}
	var pct struct {
		Inbound []any `json:"inbound"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pct); err != nil {
		t.Fatal(err)
	}
	if len(pct.Inbound) != 0 {
		t.Fatalf("literal %% matched inbound rows: %s", rec.Body)
	}

	// Blank q is a 400 with the stable code; a second project sees nothing.
	rec = jsonRequest(t, r, "GET", "/v1/search?q=%20%20", key, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("blank q: %d %s", rec.Code, rec.Body)
	}
	_, _, other, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/search?q=jordanneedle", other, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("foreign search: %d %s", rec.Code, rec.Body)
	}
	var foreign struct {
		Emails       []any `json:"emails"`
		Inbound      []any `json:"inbound"`
		Suppressions []any `json:"suppressions"`
		Domains      []any `json:"domains"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &foreign); err != nil {
		t.Fatal(err)
	}
	if len(foreign.Emails)+len(foreign.Inbound)+len(foreign.Suppressions)+len(foreign.Domains) != 0 {
		t.Fatalf("foreign project leaked hits: %s", rec.Body)
	}
}
