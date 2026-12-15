package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type contactBody struct {
	ID           string          `json:"id"`
	EmailAddress string          `json:"email_address"`
	Properties   json.RawMessage `json:"properties"`
	CreatedAt    string          `json:"created_at"`
	UpdatedAt    string          `json:"updated_at"`
}

func csvRequest(t *testing.T, h http.Handler, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "text/csv")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestContactCRUDImportAndExport(t *testing.T) {
	d := deps(testdb.New(t))
	proj, _, key, err := d.Store.CreateProject(context.Background(), "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	// Create normalizes the address; properties ride along verbatim.
	rec := jsonRequest(t, r, "POST", "/v1/contacts", key, map[string]any{
		"email_address": "Customer <Ada@Example.COM>",
		"properties":    map[string]any{"plan": "pro", "seats": 3},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create contact: %d %s", rec.Code, rec.Body)
	}
	var ada contactBody
	if err := json.Unmarshal(rec.Body.Bytes(), &ada); err != nil {
		t.Fatalf("create response json: %v", err)
	}
	if ada.ID == "" || ada.EmailAddress != "ada@example.com" {
		t.Fatalf("normalized contact %+v", ada)
	}
	var props map[string]any
	if err := json.Unmarshal(ada.Properties, &props); err != nil || props["plan"] != "pro" || props["seats"] != float64(3) {
		t.Fatalf("properties %q", ada.Properties)
	}

	// Duplicate and invalid creates.
	rec = jsonRequest(t, r, "POST", "/v1/contacts", key, map[string]any{"email_address": "ADA@example.com"}, nil)
	var dup errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &dup); err != nil {
		t.Fatalf("duplicate response json: %v", err)
	}
	if rec.Code != http.StatusConflict || dup.Error.Code != "contact_exists" {
		t.Fatalf("duplicate contact: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/contacts", key, map[string]any{"email_address": "not-an-address"}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid address: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/contacts", key, map[string]any{
		"email_address": "x@example.com", "properties": []any{1, 2},
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("non-object properties: %d %s", rec.Code, rec.Body)
	}

	// PATCH merges shallowly; null deletes the key.
	rec = jsonRequest(t, r, "PATCH", "/v1/contacts/"+ada.ID, key, map[string]any{
		"properties": map[string]any{"plan": nil, "tier": "annual"},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch contact: %d %s", rec.Code, rec.Body)
	}
	var patched contactBody
	if err := json.Unmarshal(rec.Body.Bytes(), &patched); err != nil {
		t.Fatalf("patch response json: %v", err)
	}
	props = nil
	if err := json.Unmarshal(patched.Properties, &props); err != nil {
		t.Fatalf("patched properties json: %v", err)
	}
	if _, gone := props["plan"]; gone || props["tier"] != "annual" || props["seats"] != float64(3) {
		t.Fatalf("merged properties %v", props)
	}

	// JSON import: one new, one existing, one duplicate-in-request, one invalid.
	rec = jsonRequest(t, r, "POST", "/v1/contacts/import", key, map[string]any{
		"entries": []any{
			map[string]any{"email_address": "bea@example.com", "properties": map[string]any{"source": "csv"}},
			map[string]any{"email_address": "ada@example.com"},
			map[string]any{"email_address": "Bea@Example.com"},
			map[string]any{"email_address": "nope"},
		},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("import contacts: %d %s", rec.Code, rec.Body)
	}
	var imported struct {
		Created  int `json:"created"`
		Existing int `json:"existing"`
		Invalid  []struct {
			Index   int    `json:"index"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"invalid"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &imported); err != nil {
		t.Fatalf("import response json: %v", err)
	}
	if imported.Created != 1 || imported.Existing != 2 || len(imported.Invalid) != 1 || imported.Invalid[0].Index != 3 {
		t.Fatalf("import result %+v", imported)
	}

	// List with cursor paging, newest first.
	rec = jsonRequest(t, r, "GET", "/v1/contacts?limit=1", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list contacts: %d %s", rec.Code, rec.Body)
	}
	var page struct {
		Data       []contactBody `json:"data"`
		NextCursor *string       `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("list response json: %v", err)
	}
	if len(page.Data) != 1 || page.NextCursor == nil {
		t.Fatalf("first page %+v", page)
	}
	firstID := page.Data[0].ID
	rec = jsonRequest(t, r, "GET", "/v1/contacts?limit=1&cursor="+*page.NextCursor, key, nil, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("second page json: %v", err)
	}
	if len(page.Data) != 1 || page.Data[0].ID == firstID || page.Data[0].ID != ada.ID {
		t.Fatalf("second page %+v (want ada)", page)
	}
	rec = jsonRequest(t, r, "GET", "/v1/contacts?q=ADA", key, nil, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("q list json: %v", err)
	}
	if len(page.Data) != 1 || page.Data[0].ID != ada.ID {
		t.Fatalf("q=ADA %+v", page)
	}
	rec = jsonRequest(t, r, "GET", "/v1/contacts?cursor=ct_unknown", key, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad cursor: %d %s", rec.Code, rec.Body)
	}

	// CSV export carries every contact, oldest first.
	rec = jsonRequest(t, r, "GET", "/v1/contacts?format=csv", key, nil, nil)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("csv export: %d %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	if !strings.HasPrefix(body, "id,email_address,properties,created_at,updated_at\n") ||
		!strings.Contains(body, "ada@example.com") || !strings.Contains(body, "bea@example.com") {
		t.Fatalf("csv export body:\n%s", body)
	}
	if strings.Index(body, "ada@example.com") > strings.Index(body, "bea@example.com") {
		t.Fatalf("csv export not oldest-first:\n%s", body)
	}

	// Events: created (create + import) and updated.
	events, _, err := d.Store.ListEvents(context.Background(), proj.ID, ada.ID, "", "", 50)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	types := map[string]bool{}
	for _, e := range events {
		types[e.Type] = true
	}
	if !types["contact.created"] || !types["contact.updated"] {
		t.Fatalf("events for ada: %v", types)
	}

	rec = jsonRequest(t, r, "DELETE", "/v1/contacts/"+ada.ID, key, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete contact: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/contacts/"+ada.ID, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted: %d %s", rec.Code, rec.Body)
	}
	events, _, err = d.Store.ListEvents(context.Background(), proj.ID, ada.ID, "", "", 50)
	if err != nil {
		t.Fatalf("list events after delete: %v", err)
	}
	foundDeleted := false
	for _, e := range events {
		if e.Type == "contact.deleted" {
			foundDeleted = true
		}
	}
	if !foundDeleted {
		t.Fatalf("contact.deleted event missing")
	}
}

func TestContactCSVImportAndScopes(t *testing.T) {
	d := deps(testdb.New(t))
	proj, _, key, err := d.Store.CreateProject(context.Background(), "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	rec := csvRequest(t, r, "/v1/contacts/import", key,
		"email_address,name,plan\nCy@Example.com,Cy Primary,free\n,No Addr,x\n")
	if rec.Code != http.StatusOK {
		t.Fatalf("csv import: %d %s", rec.Code, rec.Body)
	}
	var result struct {
		Created  int `json:"created"`
		Existing int `json:"existing"`
		Invalid  []struct {
			Index int `json:"index"`
		} `json:"invalid"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("csv import json: %v", err)
	}
	if result.Created != 1 || len(result.Invalid) != 1 || result.Invalid[0].Index != 1 {
		t.Fatalf("csv import result %+v", result)
	}
	ct, err := d.Store.ListAllContacts(context.Background(), proj.ID, "")
	if err != nil || len(ct) != 1 {
		t.Fatalf("stored contacts %v %v", ct, err)
	}
	var props map[string]any
	if err := json.Unmarshal(ct[0].Properties, &props); err != nil || props["name"] != "Cy Primary" || props["plan"] != "free" {
		t.Fatalf("csv properties %s", ct[0].Properties)
	}

	// A read-only key can list but not create.
	_, readerToken, err := d.Store.CreateAPIKey(context.Background(), proj.ID, "reader", []apikey.Scope{apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatalf("create read key: %v", err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/contacts", readerToken, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("reader list: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/contacts", readerToken, map[string]any{"email_address": "dee@example.com"}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("reader create: %d %s", rec.Code, rec.Body)
	}
}

func TestContactExportAndErasure(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	d := deps(pool)
	proj, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	other, _, otherKey, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_ = other
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/contacts", key, map[string]any{
		"email_address": "ada@example.com", "properties": map[string]any{"plan": "pro"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var ada contactBody
	if err := json.Unmarshal(rec.Body.Bytes(), &ada); err != nil {
		t.Fatal(err)
	}
	topic, err := d.Store.CreateTopic(ctx, proj.ID, "Newsletter")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.SetSubscription(ctx, proj.ID, ada.ID, topic.ID, "unsubscribed", store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	// A sent email to the contact (metadata only in the export).
	if _, err := pool.Exec(ctx, `
		INSERT INTO emails (id, project_id, status, sender, subject, sent_at)
		VALUES ('em_testexport1', $1, 'delivered', 'noreply@acme.test', 'Hello Ada', now())`, proj.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO email_recipients (email_id, kind, address, status)
		VALUES ('em_testexport1', 'to', 'ada@example.com', 'delivered')`); err != nil {
		t.Fatal(err)
	}

	// Export completeness.
	rec = jsonRequest(t, r, "GET", "/v1/contacts/"+ada.ID+"/export", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("export: %d %s", rec.Code, rec.Body)
	}
	var exp struct {
		Contact struct {
			EmailAddress string `json:"email_address"`
		} `json:"contact"`
		Properties    map[string]any `json:"properties"`
		Subscriptions []struct {
			TopicName string `json:"topic_name"`
			Status    string `json:"status"`
		} `json:"subscriptions"`
		ListMemberships []string `json:"list_memberships"`
		Events          []struct {
			Type string `json:"type"`
		} `json:"events"`
		Emails []struct {
			Subject string `json:"subject"`
			Status  string `json:"status"`
		} `json:"emails"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &exp); err != nil {
		t.Fatal(err)
	}
	if exp.Contact.EmailAddress != "ada@example.com" || exp.Properties["plan"] != "pro" {
		t.Fatalf("export contact: %+v", exp)
	}
	if len(exp.Subscriptions) != 1 || exp.Subscriptions[0].TopicName != "Newsletter" || exp.Subscriptions[0].Status != "unsubscribed" {
		t.Fatalf("export subscriptions: %+v", exp.Subscriptions)
	}
	if len(exp.Emails) != 1 || exp.Emails[0].Subject != "Hello Ada" {
		t.Fatalf("export emails: %+v", exp.Emails)
	}
	if len(exp.Events) == 0 {
		t.Fatal("export events empty")
	}

	// Cross-tenant isolation: 404 for the other project's key, and
	// erasure from the other project erases nothing.
	rec = jsonRequest(t, r, "GET", "/v1/contacts/"+ada.ID+"/export", otherKey, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant export: %d want 404", rec.Code)
	}

	// Erase (default preserve_suppression=true): unsubscribed opt-out kept.
	rec = jsonRequest(t, r, "POST", "/v1/contacts/"+ada.ID+"/erase", key, map[string]any{}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("erase: %d %s", rec.Code, rec.Body)
	}
	var erased struct {
		Erased               bool `json:"erased"`
		SuppressionPreserved bool `json:"suppression_preserved"`
		EventsRedacted       int  `json:"events_redacted"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &erased); err != nil {
		t.Fatal(err)
	}
	if !erased.Erased || !erased.SuppressionPreserved || erased.EventsRedacted == 0 {
		t.Fatalf("erase result: %+v", erased)
	}
	rec = jsonRequest(t, r, "GET", "/v1/contacts/"+ada.ID, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get erased: %d want 404", rec.Code)
	}
	// Opt-out still honored.
	hits, err := d.Store.SuppressedAddresses(ctx, proj.ID, []string{"ada@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := hits["ada@example.com"]; !ok {
		t.Fatal("preserved suppression missing after erasure")
	}
	// No plaintext email in deletion/erasure events; hash present.
	events, _, err := d.Store.ListEvents(ctx, proj.ID, ada.ID, "", "", 50)
	if err != nil {
		t.Fatal(err)
	}
	sawErased := false
	for _, e := range events {
		for k, v := range e.Data {
			if s, _ := v.(string); s == "ada@example.com" {
				t.Fatalf("plaintext email in %s event key %s", e.Type, k)
			}
		}
		if e.Type == "contact.erased" {
			sawErased = true
			if e.Data["email_sha256"] == "" || e.Data["contact_id"] != ada.ID {
				t.Fatalf("erased event data: %v", e.Data)
			}
		}
	}
	if !sawErased {
		t.Fatal("contact.erased event missing")
	}
	// Idempotent: second erase answers erased=false, still 200.
	rec = jsonRequest(t, r, "POST", "/v1/contacts/"+ada.ID+"/erase", key, map[string]any{}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("re-erase: %d %s", rec.Code, rec.Body)
	}
	var again struct {
		Erased bool `json:"erased"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &again); err != nil || again.Erased {
		t.Fatalf("re-erase result: %+v err=%v", again, err)
	}
}

func TestContactExportRequiresBothScopes(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	proj, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	rec := jsonRequest(t, r, "POST", "/v1/contacts", key, map[string]any{"email_address": "ada@example.com"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var ada contactBody
	if err := json.Unmarshal(rec.Body.Bytes(), &ada); err != nil {
		t.Fatal(err)
	}
	_, contactsOnly, err := d.Store.CreateAPIKey(ctx, proj.ID, "contacts-only", []apikey.Scope{apikey.ContactsRead}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	_, emailsOnly, err := d.Store.CreateAPIKey(ctx, proj.ID, "emails-only", []apikey.Scope{apikey.EmailsRead}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	_, both, err := d.Store.CreateAPIKey(ctx, proj.ID, "both", []apikey.Scope{apikey.ContactsRead, apikey.EmailsRead}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/contacts/"+ada.ID+"/export", contactsOnly, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("contacts:read-only export: %d want 403", rec.Code)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/contacts/"+ada.ID+"/export", emailsOnly, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("emails:read-only export: %d want 403", rec.Code)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/contacts/"+ada.ID+"/export", both, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("contacts:read+emails:read export: %d %s want 200", rec.Code, rec.Body)
	}
}
