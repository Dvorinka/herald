package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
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
	stored, _, err := d.Store.StoreInboundRaw(ctx, projectID, "push", []string{"b@example.com"}, raw, sha[:], sha[:], nil, "", "")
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

func TestSearchByIDPrefix(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	d := deps(pool)
	d.OutboundProvider = "smtp"
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "billing@example.com", "to": []string{"someone@example.com"}, "subject": "plain subject", "text": "body",
	}, nil)
	if rec.Code != http.StatusAccepted && rec.Code != http.StatusCreated {
		t.Fatalf("send email: %d %s", rec.Code, rec.Body)
	}
	var sent struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil || sent.ID == "" {
		t.Fatalf("send response id: %v %s", err, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/suppressions", key, map[string]any{"address": "blocked@example.com", "reason": "test"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create suppression: %d %s", rec.Code, rec.Body)
	}
	var sup struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sup); err != nil || sup.ID == "" {
		t.Fatalf("suppression response id: %v %s", err, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": "prefix.example.com", "provider": "smtp"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create domain: %d %s", rec.Code, rec.Body)
	}
	var dom struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dom); err != nil || dom.ID == "" {
		t.Fatalf("domain response id: %v %s", err, rec.Body)
	}

	type groups struct {
		Emails []struct {
			ID string `json:"id"`
		} `json:"emails"`
		Suppressions []struct {
			ID string `json:"id"`
		} `json:"suppressions"`
		Domains []struct {
			ID string `json:"id"`
		} `json:"domains"`
	}
	search := func(q string) groups {
		rec := jsonRequest(t, r, "GET", "/v1/search?q="+url.QueryEscape(q), key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("search %q: %d %s", q, rec.Code, rec.Body)
		}
		var out groups
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// A short id-body prefix (first 6 body chars) finds the email even
	// though no searchable field contains that text.
	if got := search(sent.ID[:10]); len(got.Emails) != 1 || got.Emails[0].ID != sent.ID {
		t.Fatalf("email id-prefix hits = %+v, want %s", got.Emails, sent.ID)
	}
	// The full id also works, lower-cased (body match is case-insensitive).
	full := search(strings.ToLower(sent.ID))
	if len(full.Emails) != 1 || full.Emails[0].ID != sent.ID {
		t.Fatalf("email full lower id hits = %+v, want %s", full.Emails, sent.ID)
	}
	if got := search(sup.ID[:10]); len(got.Suppressions) != 1 || got.Suppressions[0].ID != sup.ID {
		t.Fatalf("suppression id-prefix hits = %+v, want %s", got.Suppressions, sup.ID)
	}
	if got := search(dom.ID[:10]); len(got.Domains) != 1 || got.Domains[0].ID != dom.ID {
		t.Fatalf("domain id-prefix hits = %+v, want %s", got.Domains, dom.ID)
	}
	// A bare type prefix with no body characters is a plain substring
	// search and must not match by id.
	if got := search("em_"); len(got.Emails) != 0 {
		t.Fatalf("bare em_ matched by id: %+v", got.Emails)
	}
	// Foreign project: the same id prefix leaks nothing.
	_, _, other, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/search?q="+url.QueryEscape(sent.ID[:10]), other, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("foreign id search: %d %s", rec.Code, rec.Body)
	}
	var foreign groups
	if err := json.Unmarshal(rec.Body.Bytes(), &foreign); err != nil {
		t.Fatal(err)
	}
	if len(foreign.Emails) != 0 {
		t.Fatalf("foreign id-prefix leaked: %+v", foreign.Emails)
	}
}
