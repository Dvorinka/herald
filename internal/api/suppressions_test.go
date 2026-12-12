package api

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestSuppressionValidationNormalizationAndProjectScope(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/suppressions", key, map[string]any{
		"address": "Customer <Blocked@Example.COM>", "reason": "  mistyped address  ",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create address suppression: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Address string `json:"address"`
		Reason  string `json:"reason"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("create response json: %v", err)
	}
	if created.ID == "" || created.Type != "manual" || created.Address != "blocked@example.com" || created.Reason != "mistyped address" {
		t.Fatalf("normalized suppression %+v", created)
	}

	rec = jsonRequest(t, r, "POST", "/v1/suppressions", key, map[string]any{
		"address": "BLOCKED@example.com", "reason": "duplicate",
	}, nil)
	var duplicateBody errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &duplicateBody); err != nil {
		t.Fatalf("duplicate response json: %v", err)
	}
	if rec.Code != http.StatusConflict || duplicateBody.Error.Code != "suppression_exists" {
		t.Fatalf("duplicate suppression: %d %s", rec.Code, rec.Body)
	}

	rec = jsonRequest(t, r, "POST", "/v1/suppressions", key, map[string]any{
		"type": "bounce", "domain": "MAIL.Example.NET", "reason": "remote 550",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create domain suppression: %d %s", rec.Code, rec.Body)
	}
	var domain struct {
		Type   string `json:"type"`
		Domain string `json:"domain"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &domain); err != nil || domain.Type != "bounce" || domain.Domain != "mail.example.net" {
		t.Fatalf("domain suppression response %q", rec.Body)
	}

	rec = jsonRequest(t, r, "GET", "/v1/suppressions?type=manual", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list manual suppressions: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Data []struct {
			Address *string `json:"address"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Data) != 1 || list.Data[0].Address == nil || *list.Data[0].Address != "blocked@example.com" {
		t.Fatalf("manual list %q", rec.Body)
	}
	rec, body := do(t, r, "GET", "/v1/suppressions?type=bogus", map[string]string{"Authorization": "Bearer " + key})
	if rec.Code != http.StatusBadRequest || body.Error.Code != "invalid_request" {
		t.Fatalf("invalid type filter: %d %s", rec.Code, rec.Body)
	}

	for _, tc := range []map[string]any{
		{"address": "a@example.com", "domain": "example.com", "reason": "both targets"},
		{"reason": "no target"},
		{"address": "not an address", "reason": "bad address"},
		{"domain": "bad_domain.example", "reason": "bad domain"},
		{"domain": "-bad.example", "reason": "bad domain"},
		{"domain": "bad..example", "reason": "bad domain"},
		{"domain": "https://example.com", "reason": "bad domain"},
		{"domain": "example.com", "reason": "   "},
		{"domain": "example.com", "reason": "bad type", "type": "soft"},
	} {
		rec = jsonRequest(t, r, "POST", "/v1/suppressions", key, tc, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid suppression %+v: %d %s", tc, rec.Code, rec.Body)
		}
	}

	_, _, otherKey, err := d.Store.CreateProject(context.Background(), "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/suppressions", otherKey, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("other project list: %d %s", rec.Code, rec.Body)
	}
	var isolated struct {
		Data []any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &isolated); err != nil || len(isolated.Data) != 0 {
		t.Fatalf("suppressions leaked across projects: %d %s", rec.Code, rec.Body)
	}
}

func TestGetSuppressionByID(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	rec := jsonRequest(t, r, "POST", "/v1/suppressions", key, map[string]any{
		"type": "bounce", "domain": "dead.example", "reason": "remote 550", "notes": "n1",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("seed: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/suppressions/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get suppression: %d %s", rec.Code, rec.Body)
	}
	var got struct {
		ID     string  `json:"id"`
		Type   string  `json:"type"`
		Domain *string `json:"domain"`
		Reason string  `json:"reason"`
		Notes  *string `json:"notes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.ID != created.ID || got.Type != "bounce" || got.Domain == nil || *got.Domain != "dead.example" || got.Reason != "remote 550" || got.Notes == nil || *got.Notes != "n1" {
		t.Fatalf("single suppression %q", rec.Body)
	}
	rec, body := do(t, r, "GET", "/v1/suppressions/sup_nope", map[string]string{"Authorization": "Bearer " + key})
	if rec.Code != http.StatusNotFound || body.Error.Code != "not_found" {
		t.Fatalf("unknown suppression: %d %s", rec.Code, rec.Body)
	}
	_, _, otherKey, err := d.Store.CreateProject(context.Background(), "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/suppressions/"+created.ID, otherKey, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("foreign suppression: %d %s", rec.Code, rec.Body)
	}
}

func TestSuppressionImportSkipsExistingAndReportsInvalid(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/suppressions", key, map[string]any{
		"address": "already@example.com", "reason": "existing entry",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("seed suppression: %d %s", rec.Code, rec.Body)
	}

	rec = jsonRequest(t, r, "POST", "/v1/suppressions/import", key, map[string]any{
		"entries": []any{
			map[string]any{"address": "New <One@Example.COM>", "reason": "imported"},
			map[string]any{"address": "ALREADY@example.com", "reason": "duplicate"},
			map[string]any{"domain": "bad_domain.example", "reason": "bad"},
			map[string]any{"type": "bounce", "domain": "Mail.Example.NET", "reason": "remote 550"},
			map[string]any{"address": "one@example.com", "reason": "same-batch duplicate"},
		},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	var result struct {
		Created  int `json:"created"`
		Existing int `json:"existing"`
		Invalid  []struct {
			Index   int    `json:"index"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"invalid"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("import response json: %v", err)
	}
	if result.Created != 2 || result.Existing != 2 || len(result.Invalid) != 1 ||
		result.Invalid[0].Index != 2 || result.Invalid[0].Code != "invalid_request" {
		t.Fatalf("import result %+v", result)
	}

	rec = jsonRequest(t, r, "GET", "/v1/suppressions", key, nil, nil)
	var list struct {
		Data []struct {
			Address *string `json:"address"`
			Domain  *string `json:"domain"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 3 {
		t.Fatalf("imported suppressions %q", rec.Body)
	}

	for _, body := range []map[string]any{
		{"entries": []any{}},
		{"entries": nil},
	} {
		rec = jsonRequest(t, r, "POST", "/v1/suppressions/import", key, body, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("empty import %+v: %d %s", body, rec.Code, rec.Body)
		}
	}
}

func TestSendDropsOnlySuppressedRecipientsAndRecordsThem(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	for _, suppression := range []map[string]any{
		{"address": "blocked@example.com", "reason": "manual block"},
		{"domain": "blocked.test", "reason": "domain block"},
	} {
		rec := jsonRequest(t, r, "POST", "/v1/suppressions", key, suppression, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create suppression %+v: %d %s", suppression, rec.Code, rec.Body)
		}
	}

	rec := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "Sender <sender@example.com>", "subject": "Partially suppressed", "text": "body",
		"to":  []string{"good@example.com", "blocked@example.com"},
		"cc":  []string{"copy@blocked.test"},
		"bcc": []string{"hidden@example.com"},
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("partially suppressed send: %d %s", rec.Code, rec.Body)
	}
	var accepted struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil || accepted.ID == "" || accepted.Status != "queued" {
		t.Fatalf("send response %q", rec.Body)
	}

	rows, err := d.DB.Query(context.Background(), `SELECT kind, address, status FROM email_recipients WHERE email_id = $1 ORDER BY kind, address`, accepted.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var recipients []string
	for rows.Next() {
		var kind, address, status string
		if err := rows.Scan(&kind, &address, &status); err != nil {
			t.Fatal(err)
		}
		recipients = append(recipients, kind+":"+address+":"+status)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{"bcc:hidden@example.com:queued", "to:good@example.com:queued"}
	if len(recipients) != len(want) {
		t.Fatalf("stored recipients %v, want %v", recipients, want)
	}
	for i := range want {
		if recipients[i] != want[i] {
			t.Fatalf("stored recipients %v, want %v", recipients, want)
		}
	}

	eventRows, err := d.DB.Query(context.Background(), `
		SELECT data->>'recipient', data->>'reason' FROM events
		WHERE subject_id = $1 AND type = 'email.suppressed'`, accepted.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer eventRows.Close()
	var suppressed []string
	for eventRows.Next() {
		var address, reason string
		if err := eventRows.Scan(&address, &reason); err != nil {
			t.Fatal(err)
		}
		suppressed = append(suppressed, address+" ("+reason+")")
	}
	if err := eventRows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(suppressed)
	wantSuppressed := []string{"blocked@example.com (manual block)", "copy@blocked.test (domain block)"}
	if len(suppressed) != len(wantSuppressed) {
		t.Fatalf("suppression events %v, want %v", suppressed, wantSuppressed)
	}
	for i := range wantSuppressed {
		if suppressed[i] != wantSuppressed[i] {
			t.Fatalf("suppression events %v, want %v", suppressed, wantSuppressed)
		}
	}
}

func TestSuppressionSearchMatchesAddressAndDomain(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	for _, body := range []map[string]any{
		{"address": "Jordan.Lee@Example.com", "reason": "hard bounce"},
		{"type": "bounce", "domain": "Inactive.Example", "reason": "dead domain"},
		{"type": "complaint", "address": "casey@example.net", "reason": "spam report"},
	} {
		rec := jsonRequest(t, r, "POST", "/v1/suppressions", key, body, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("seed suppression %+v: %d %s", body, rec.Code, rec.Body)
		}
	}

	cases := []struct {
		path string
		want []string
	}{
		{"/v1/suppressions?q=jordan", []string{"address:jordan.lee@example.com"}},
		{"/v1/suppressions?q=INACTIVE", []string{"domain:inactive.example"}},
		{"/v1/suppressions?q=example.com&type=manual", []string{"address:jordan.lee@example.com"}},
		{"/v1/suppressions?q=example.com&type=complaint", nil},
		{"/v1/suppressions?q=nomatch", nil},
	}
	for _, tc := range cases {
		rec := jsonRequest(t, r, "GET", tc.path, key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", tc.path, rec.Code, rec.Body)
		}
		var list struct {
			Data []struct {
				Address *string `json:"address"`
				Domain  *string `json:"domain"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
			t.Fatalf("%s: %v", tc.path, err)
		}
		var got []string
		for _, s := range list.Data {
			if s.Address != nil {
				got = append(got, "address:"+*s.Address)
			} else {
				got = append(got, "domain:"+*s.Domain)
			}
		}
		if len(got) != len(tc.want) {
			t.Fatalf("%s: got %v, want %v", tc.path, got, tc.want)
		}
		for i := range tc.want {
			if got[i] != tc.want[i] {
				t.Fatalf("%s: got %v, want %v", tc.path, got, tc.want)
			}
		}
	}

	rec := jsonRequest(t, r, "GET", "/v1/suppressions?q="+strings.Repeat("a", 201), key, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("long q: %d %s, want 400", rec.Code, rec.Body)
	}
}

func TestListSuppressionTypeCounts(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	for _, tc := range []struct{ typ, addr string }{
		{"bounce", "bounce1@example.com"},
		{"bounce", "bounce2@example.com"},
		{"complaint", "complaint@example.com"},
		{"manual", "manual@example.com"},
	} {
		rec := jsonRequest(t, r, "POST", "/v1/suppressions", key, map[string]any{
			"type": tc.typ, "address": tc.addr, "reason": "counts probe",
		}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", tc.addr, rec.Code, rec.Body)
		}
	}

	type countsPage struct {
		TypeCounts map[string]int `json:"type_counts"`
	}
	get := func(path string) countsPage {
		rec := jsonRequest(t, r, "GET", path, key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
		}
		var page countsPage
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatalf("GET %s json: %v", path, err)
		}
		return page
	}
	want := map[string]int{"bounce": 2, "complaint": 1, "manual": 1}
	if got := get("/v1/suppressions?limit=1").TypeCounts; len(got) != 3 || got["bounce"] != want["bounce"] || got["complaint"] != want["complaint"] || got["manual"] != want["manual"] {
		t.Fatalf("type_counts beyond loaded page: got %v want %v", got, want)
	}
	// The type filter must not shrink the facet totals.
	if got := get("/v1/suppressions?type=manual").TypeCounts; got["bounce"] != 2 {
		t.Fatalf("type_counts with type filter: got %v", got)
	}
	// q scopes the totals; untouched types come back as zero, not absent.
	got := get("/v1/suppressions?q=bounce1").TypeCounts
	if got["bounce"] != 1 || got["complaint"] != 0 || got["manual"] != 0 {
		t.Fatalf("type_counts with q: got %v", got)
	}
}

func TestListSuppressionsPagination(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	ids := make([]string, 0, 3)
	for _, addr := range []string{"one@example.com", "two@example.com", "three@example.com"} {
		rec := jsonRequest(t, r, "POST", "/v1/suppressions", key, map[string]any{
			"address": addr, "reason": "pagination probe",
		}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", addr, rec.Code, rec.Body)
		}
		var created struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.ID == "" {
			t.Fatalf("created suppression %q", rec.Body)
		}
		ids = append(ids, created.ID)
	}

	type page struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		NextCursor *string `json:"next_cursor"`
	}
	// Newest first: page of two carries a cursor, the rest follows it.
	rec := jsonRequest(t, r, "GET", "/v1/suppressions?limit=2", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("first page: %d %s", rec.Code, rec.Body)
	}
	var first page
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
		t.Fatalf("first page json: %v", err)
	}
	if len(first.Data) != 2 || first.Data[0].ID != ids[2] || first.Data[1].ID != ids[1] || first.NextCursor == nil || *first.NextCursor != ids[1] {
		t.Fatalf("first page %+v, ids %v", first, ids)
	}

	rec = jsonRequest(t, r, "GET", "/v1/suppressions?limit=2&cursor="+*first.NextCursor, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("second page: %d %s", rec.Code, rec.Body)
	}
	var second page
	if err := json.Unmarshal(rec.Body.Bytes(), &second); err != nil {
		t.Fatalf("second page json: %v", err)
	}
	if len(second.Data) != 1 || second.Data[0].ID != ids[0] || second.NextCursor != nil {
		t.Fatalf("second page %+v, ids %v", second, ids)
	}

	// Unknown and foreign cursors are a 400, never an empty page or a leak.
	for _, tc := range []struct{ name, path, key string }{
		{"unknown", "/v1/suppressions?cursor=sup_nope", key},
	} {
		rec := jsonRequest(t, r, "GET", tc.path, tc.key, nil, nil)
		var body errorBody
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s cursor json: %v", tc.name, err)
		}
		if rec.Code != http.StatusBadRequest || body.Error.Code != "invalid_cursor" {
			t.Fatalf("%s cursor: %d %s", tc.name, rec.Code, rec.Body)
		}
	}
	_, _, otherKey, err := d.Store.CreateProject(context.Background(), "initech", "Initech", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/suppressions?cursor="+ids[2], otherKey, nil, nil)
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("foreign cursor json: %v", err)
	}
	if rec.Code != http.StatusBadRequest || body.Error.Code != "invalid_cursor" {
		t.Fatalf("foreign cursor: %d %s", rec.Code, rec.Body)
	}
}
