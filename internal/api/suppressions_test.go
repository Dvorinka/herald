package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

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

func TestSuppressionTypeSMSParity(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/suppressions", key, map[string]any{
		"type": "sms", "address": "+14155550199", "reason": "sms opt-out",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create sms suppression: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		Type    string  `json:"type"`
		Address *string `json:"address"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.Type != "sms" || created.Address == nil || *created.Address != "+14155550199" {
		t.Fatalf("sms suppression response %q err=%v", rec.Body, err)
	}
	rec = jsonRequest(t, r, "POST", "/v1/suppressions", key, map[string]any{
		"address": "someone@example.com", "reason": "email block",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create email suppression: %d %s", rec.Code, rec.Body)
	}

	rec = jsonRequest(t, r, "GET", "/v1/suppressions?type=sms", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list type=sms: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Data []struct {
			Type    string  `json:"type"`
			Address *string `json:"address"`
		} `json:"data"`
		TypeCounts map[string]int `json:"type_counts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Data) != 1 || list.Data[0].Type != "sms" || list.Data[0].Address == nil || *list.Data[0].Address != "+14155550199" {
		t.Fatalf("type=sms list %q err=%v", rec.Body, err)
	}
	if list.TypeCounts["sms"] != 1 {
		t.Fatalf("type_counts[sms]=%d, want 1 (%v)", list.TypeCounts["sms"], list.TypeCounts)
	}
	rec = jsonRequest(t, r, "GET", "/v1/suppressions?type=manual", key, nil, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Data) != 1 || list.Data[0].Type != "manual" {
		t.Fatalf("type=manual must exclude sms: %q", rec.Body)
	}

	// Formatted phone numbers normalize to canonical E.164 on store; invalid
	// phone numbers and domain-targeted SMS suppressions are rejected.
	rec = jsonRequest(t, r, "POST", "/v1/suppressions", key, map[string]any{
		"type": "sms", "address": "+1 (415) 555-0198", "reason": "formatted",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create formatted sms suppression: %d %s", rec.Code, rec.Body)
	}
	var formatted struct {
		Type    string  `json:"type"`
		Address *string `json:"address"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &formatted); err != nil || formatted.Type != "sms" || formatted.Address == nil || *formatted.Address != "+14155550198" {
		t.Fatalf("formatted sms suppression response %q err=%v", rec.Body, err)
	}
	for _, bad := range []map[string]any{
		{"type": "sms", "address": "not-a-phone", "reason": "bad"},
		{"type": "sms", "domain": "example.com", "reason": "bad domain"},
	} {
		rec = jsonRequest(t, r, "POST", "/v1/suppressions", key, bad, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid sms suppression %+v: %d %s", bad, rec.Code, rec.Body)
		}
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

func TestSuppressionCSVExport(t *testing.T) {
	d := deps(testdb.New(t))
	project, _, key, err := d.Store.CreateProject(context.Background(), "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/suppressions", key, map[string]any{
		"address": "blocked@example.com", "reason": `said "no", loudly`,
		"notes": "first line\nsecond, line",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create address suppression: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/suppressions", key, map[string]any{
		"type": "bounce", "domain": "mail.example.net", "reason": "remote 550",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create domain suppression: %d %s", rec.Code, rec.Body)
	}

	parseCSV := func(recBody string) [][]string {
		rows, err := csv.NewReader(strings.NewReader(recBody)).ReadAll()
		if err != nil {
			t.Fatalf("parse csv %q: %v", recBody, err)
		}
		return rows
	}

	rec = jsonRequest(t, r, "GET", "/v1/suppressions?format=csv", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("csv export: %d %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("csv export content type %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); cd != `attachment; filename="suppressions.csv"` {
		t.Fatalf("csv export disposition %q", cd)
	}
	if !strings.Contains(rec.Body.String(), `"said ""no"", loudly"`) {
		t.Fatalf("csv export does not quote the reason cell: %q", rec.Body.String())
	}
	rows := parseCSV(rec.Body.String())
	wantHeader := []string{"address", "domain", "type", "reason", "notes", "created_at"}
	if len(rows) != 3 || strings.Join(rows[0], ",") != strings.Join(wantHeader, ",") {
		t.Fatalf("csv export rows %q", rows)
	}
	byTarget := map[string][]string{}
	for _, row := range rows[1:] {
		target := row[0]
		if target == "" {
			target = row[1]
		}
		byTarget[target] = row
	}
	addrRow := byTarget["blocked@example.com"]
	if addrRow == nil || addrRow[1] != "" || addrRow[2] != "manual" ||
		addrRow[3] != `said "no", loudly` || addrRow[4] != "first line\nsecond, line" {
		t.Fatalf("csv address row %q", addrRow)
	}
	if _, err := time.Parse(time.RFC3339, addrRow[5]); err != nil {
		t.Fatalf("csv created_at %q: %v", addrRow[5], err)
	}
	domainRow := byTarget["mail.example.net"]
	if domainRow == nil || domainRow[0] != "" || domainRow[2] != "bounce" || domainRow[3] != "remote 550" || domainRow[4] != "" {
		t.Fatalf("csv domain row %q", domainRow)
	}

	rec = jsonRequest(t, r, "GET", "/v1/suppressions?format=csv&type=bounce", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("csv type filter: %d %s", rec.Code, rec.Body)
	}
	if rows := parseCSV(rec.Body.String()); len(rows) != 2 || rows[1][1] != "mail.example.net" {
		t.Fatalf("csv type=bounce rows %q", rows)
	}

	rec = jsonRequest(t, r, "GET", "/v1/suppressions?format=xml", key, nil, nil)
	var errBody errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("bogus format response json: %v", err)
	}
	if rec.Code != http.StatusBadRequest || errBody.Error.Code != "invalid_request" {
		t.Fatalf("bogus format: %d %s", rec.Code, rec.Body)
	}

	// The CSV is the same data as the JSON list, so it takes the read
	// scope the list takes — and no less.
	_, readKey, err := d.Store.CreateAPIKey(context.Background(), project.ID, "reader", []apikey.Scope{apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/suppressions?format=csv", readKey, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("csv export with read key: %d %s", rec.Code, rec.Body)
	}
	_, sendKey, err := d.Store.CreateAPIKey(context.Background(), project.ID, "sender", []apikey.Scope{apikey.Send}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/suppressions?format=csv", sendKey, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("csv export with send-only key: %d %s", rec.Code, rec.Body)
	}

	_, _, otherKey, err := d.Store.CreateProject(context.Background(), "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/suppressions?format=csv", otherKey, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("other project csv export: %d %s", rec.Code, rec.Body)
	}
	if rows := parseCSV(rec.Body.String()); len(rows) != 1 {
		t.Fatalf("other project csv rows leaked: %q", rows)
	}

	rec = jsonRequest(t, r, "GET", "/v1/suppressions", key, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("default list stays JSON: %d %s", rec.Code, rec.Header().Get("Content-Type"))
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
	// q also matches reason, mirroring the list read.
	if got := get("/v1/suppressions?q=counts%20probe").TypeCounts; got["bounce"] != 2 || got["complaint"] != 1 || got["manual"] != 1 {
		t.Fatalf("type_counts with reason q: got %v", got)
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

	// Pagination composes with the existing filters.
	rec = jsonRequest(t, r, "GET", "/v1/suppressions?limit=1&q=one@example.com", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("filtered page: %d %s", rec.Code, rec.Body)
	}
	var filteredPage page
	if err := json.Unmarshal(rec.Body.Bytes(), &filteredPage); err != nil {
		t.Fatalf("filtered page json: %v", err)
	}
	if len(filteredPage.Data) != 1 || filteredPage.Data[0].ID != ids[0] || filteredPage.NextCursor != nil {
		t.Fatalf("filtered page %+v, ids %v", filteredPage, ids)
	}
	rec = jsonRequest(t, r, "GET", "/v1/suppressions?type=bounce", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("type-filtered page: %d %s", rec.Code, rec.Body)
	}
	var bouncePage page
	if err := json.Unmarshal(rec.Body.Bytes(), &bouncePage); err != nil {
		t.Fatalf("type-filtered page json: %v", err)
	}
	if len(bouncePage.Data) != 0 || bouncePage.NextCursor != nil {
		t.Fatalf("type-filtered page %+v, want empty", bouncePage)
	}

	// CSV export ignores cursor/limit and stays the full filtered list.
	rec = jsonRequest(t, r, "GET", "/v1/suppressions?format=csv&limit=1&cursor=sup_nope", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("csv export: %d %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("csv export content-type %q", ct)
	}
	csvBody := rec.Body.String()
	for _, addr := range []string{"one@example.com", "two@example.com", "three@example.com"} {
		if !strings.Contains(csvBody, addr) {
			t.Fatalf("csv export missing %s: %q", addr, csvBody)
		}
	}
	if n := strings.Count(csvBody, "\n"); n != 4 {
		t.Fatalf("csv export lines = %d, want header + 3 rows: %q", n, csvBody)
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
