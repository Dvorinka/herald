package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

type contactBody struct {
	ID         string         `json:"id"`
	Email      string         `json:"email"`
	Properties map[string]any `json:"properties"`
}

func createContactViaAPI(t *testing.T, r http.Handler, key string, body map[string]any) contactBody {
	t.Helper()
	rec := jsonRequest(t, r, "POST", "/v1/contacts", key, body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create contact: %d %s", rec.Code, rec.Body)
	}
	var out contactBody
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.ID == "" {
		t.Fatalf("bad create response %q err=%v", rec.Body, err)
	}
	return out
}

func csvContactRequest(t *testing.T, h http.Handler, key, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/v1/contacts/import", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "text/csv; charset=utf-8")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestContactCRUDValidationScopesAndEvents(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	p, _, adminKey, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, readKey, err := d.Store.CreateAPIKey(ctx, p.ID, "reader", []apikey.Scope{apikey.Read})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	contact := createContactViaAPI(t, r, adminKey, map[string]any{
		"email": "Ada@Example.com", "properties": map[string]any{"plan": "pro", "profile": map[string]any{"country": "CZ"}},
	})
	if contact.Email != "ada@example.com" || !strings.HasPrefix(contact.ID, "con_") {
		t.Fatalf("created = %+v, want normalized email and con id", contact)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/contacts", readKey, map[string]any{"email": "x@example.com"}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("create with read key: %d %s, want 403", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/contacts", adminKey, map[string]any{"email": "ada@example.com"}, nil); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate: %d %s, want 409", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/contacts", adminKey, map[string]any{"email": "bad@example.com", "properties": map[string]any{"email": "reserved"}}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("reserved property: %d %s, want 400", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/contacts/"+contact.ID, readKey, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("get with read key: %d %s, want 200", rec.Code, rec.Body)
	}

	rec := jsonRequest(t, r, "PATCH", "/v1/contacts/"+contact.ID, adminKey, map[string]any{
		"email": "ada.lovelace@example.com", "properties": map[string]any{"plan": "enterprise"},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body)
	}
	var updated contactBody
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Email != "ada.lovelace@example.com" || updated.Properties["plan"] != "enterprise" || len(updated.Properties) != 1 {
		t.Fatalf("patched = %+v, want replacement properties", updated)
	}

	var eventCount int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_type = 'contact' AND subject_id = $1 AND type IN ('contact.created','contact.updated')`, contact.ID).Scan(&eventCount); err != nil {
		t.Fatal(err)
	}
	if eventCount != 2 {
		t.Fatalf("contact create/update events = %d, want 2", eventCount)
	}
	if rec := jsonRequest(t, r, "DELETE", "/v1/contacts/"+contact.ID, readKey, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("delete with read key: %d %s, want 403", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "DELETE", "/v1/contacts/"+contact.ID, adminKey, nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s, want 204", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/contacts/"+contact.ID, adminKey, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted: %d %s, want 404", rec.Code, rec.Body)
	}
}

func TestContactListPaginationAndFilters(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	for _, email := range []string{"ada@example.com", "grace@example.com", "edsger@example.com"} {
		createContactViaAPI(t, r, key, map[string]any{"email": email, "properties": map[string]any{"team": "research"}})
	}

	rec := jsonRequest(t, r, "GET", "/v1/contacts?limit=2", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	var page struct {
		Data       []contactBody `json:"data"`
		NextCursor *string       `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || len(page.Data) != 2 || page.NextCursor == nil {
		t.Fatalf("first page = %+v err=%v, want 2 rows and cursor", page, err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/contacts?limit=2&cursor="+*page.NextCursor, key, nil, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || len(page.Data) != 1 || page.NextCursor != nil {
		t.Fatalf("second page = %+v err=%v, want 1 row and no cursor", page, err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/contacts?email=ADA@example.com", key, nil, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || len(page.Data) != 1 || page.Data[0].Email != "ada@example.com" {
		t.Fatalf("email filter = %+v err=%v", page, err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/contacts?q=research", key, nil, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || len(page.Data) != 3 {
		t.Fatalf("q filter len=%d err=%v, want 3", len(page.Data), err)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/contacts?cursor=con_missing", key, nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown cursor: %d %s, want 400", rec.Code, rec.Body)
	}
}

func TestContactCSVImportUpsertAndRowErrors(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	createContactViaAPI(t, r, key, map[string]any{"email": "ada@example.com", "properties": map[string]any{"plan": "free", "keep": "yes"}})

	body := "\ufeffemail,plan,age,active\n" +
		"ada@example.com,pro,37,true\n" +
		"grace@example.com,free,42,false\n" +
		"bad-address,x,1,true\n" +
		"ada@example.com,duplicate,1,true\n"
	rec := csvContactRequest(t, r, key, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	var result struct {
		Created   int `json:"created"`
		Updated   int `json:"updated"`
		Unchanged int `json:"unchanged"`
		Invalid   []struct {
			Row  int    `json:"row"`
			Code string `json:"code"`
		} `json:"invalid"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Created != 1 || result.Updated != 1 || result.Unchanged != 0 || len(result.Invalid) != 2 {
		t.Fatalf("import result = %+v, want 1 created, 1 updated, 0 unchanged, 2 invalid", result)
	}

	list := jsonRequest(t, r, "GET", "/v1/contacts?email=ada@example.com", key, nil, nil)
	var page struct {
		Data []contactBody `json:"data"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &page); err != nil || len(page.Data) != 1 {
		t.Fatalf("list after import = %+v err=%v", page, err)
	}
	props := page.Data[0].Properties
	if props["plan"] != "pro" || props["keep"] != "yes" || props["age"] != float64(37) || props["active"] != true {
		t.Fatalf("imported properties = %+v, want merge plus typed JSON values", props)
	}

	rec = csvContactRequest(t, r, key, "email,plan\nada@example.com,pro\n")
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Updated != 0 || result.Unchanged != 1 {
		t.Fatalf("unchanged import = %+v, want 0 updated and 1 unchanged", result)
	}
	if rec := csvContactRequest(t, r, key, "name\nAda\n"); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing email header: %d %s, want 400", rec.Code, rec.Body)
	}
	req := httptest.NewRequest("POST", "/v1/contacts/import", strings.NewReader("email\na@example.com\n"))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	wrongType := httptest.NewRecorder()
	r.ServeHTTP(wrongType, req)
	if wrongType.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("wrong content type: %d %s, want 415", wrongType.Code, wrongType.Body)
	}
}

func TestContactCSVExportRoundTripShape(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	createContactViaAPI(t, r, key, map[string]any{
		"email": "ada@example.com",
		"properties": map[string]any{
			"name": "Ada", "age": float64(37), "active": true, "trueish": "true",
			"profile": map[string]any{"country": "CZ"},
		},
	})
	createContactViaAPI(t, r, key, map[string]any{"email": "grace@example.com", "properties": map[string]any{"name": "Grace"}})

	req := httptest.NewRequest("GET", "/v1/contacts?format=csv", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("export: %d %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Content-Type"); got != contactExportContentType {
		t.Fatalf("export content type %q, want %q", got, contactExportContentType)
	}
	records, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("export is not valid csv: %v\n%s", err, rec.Body)
	}
	if len(records) != 3 {
		t.Fatalf("export rows = %d, want header + 2 contacts: %q", len(records), rec.Body)
	}
	wantHeader := []string{"email", "active", "age", "name", "profile", "trueish"}
	if strings.Join(records[0], "|") != strings.Join(wantHeader, "|") {
		t.Fatalf("header = %v, want %v", records[0], wantHeader)
	}
	if records[1][0] != "ada@example.com" || records[1][1] != "true" || records[1][2] != "37" || records[1][3] != "Ada" || records[1][5] != `"true"` {
		t.Fatalf("ada export row = %v, want typed JSON cells and JSON-quoted trueish", records[1])
	}
	var profile map[string]string
	if err := json.Unmarshal([]byte(records[1][4]), &profile); err != nil || profile["country"] != "CZ" {
		t.Fatalf("profile cell %q err=%v, want nested JSON", records[1][4], err)
	}
	if records[2][0] != "grace@example.com" || records[2][3] != "Grace" || records[2][1] != "" {
		t.Fatalf("grace export row = %v", records[2])
	}
}
