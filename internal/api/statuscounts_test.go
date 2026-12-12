package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func statusCounts(t *testing.T, rec *httptest.ResponseRecorder) map[string]int {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		StatusCounts map[string]int `json:"status_counts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("list json: %v (%s)", err, rec.Body)
	}
	if list.StatusCounts == nil {
		t.Fatalf("missing status_counts in %s", rec.Body)
	}
	return list.StatusCounts
}

func TestListEmailsStatusCounts(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	key := projectAndKey(t, d)
	r := New(d)

	acmeSent := sendFrom(t, r, key, "Acme Billing <billing@mail.acme.test>", "Acme one")
	sendFrom(t, r, key, "Acme Billing <billing@mail.acme.test>", "Acme two")
	sendFrom(t, r, key, "Ops <ops@other.example>", "Other one")
	if err := d.Store.MarkEmailSent(context.Background(), acmeSent, "smtp", "msg-1", "250 ok"); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		query string
		want  map[string]int
	}{
		{"", map[string]int{"queued": 2, "sent": 1, "in_flight": 2}},
		{"domain=mail.acme.test", map[string]int{"queued": 1, "sent": 1, "in_flight": 1}},
		{"domain=other.example", map[string]int{"queued": 1, "in_flight": 1}},
		// The status filter itself is ignored for counts.
		{"domain=mail.acme.test&status=failed", map[string]int{"queued": 1, "sent": 1, "in_flight": 1}},
		{"status=queued", map[string]int{"queued": 2, "sent": 1, "in_flight": 2}},
		{"q=acme", map[string]int{"queued": 1, "sent": 1, "in_flight": 1}},
	}
	for _, tc := range cases {
		got := statusCounts(t, jsonRequest(t, r, "GET", "/v1/emails?"+tc.query, key, nil, nil))
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("?%s status_counts %v, want %v", tc.query, got, tc.want)
		}
	}
}

func TestEmailStatusCountsCap(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	key := projectAndKey(t, d)
	r := New(d)

	var projectID string
	if err := pool.QueryRow(context.Background(), `SELECT id FROM projects LIMIT 1`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO emails (id, project_id, status, sender, subject)
		SELECT 'em_cap_' || g, $1, 'queued', 'a@mail.example', 'cap'
		FROM generate_series(1, 10005) g`, projectID); err != nil {
		t.Fatal(err)
	}

	// status=sent matches nothing, but counts ignore it and cap at 10001.
	got := statusCounts(t, jsonRequest(t, r, "GET", "/v1/emails?status=sent", key, nil, nil))
	if got["queued"] != 10001 {
		t.Fatalf("capped queued count = %d, want 10001 (%v)", got["queued"], got)
	}
}

func TestListEmailsInFlightFilter(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	key := projectAndKey(t, d)
	r := New(d)

	var projectID string
	if err := pool.QueryRow(context.Background(), `SELECT id FROM projects LIMIT 1`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][2]string{
		{"em_flight_sched", "scheduled"}, {"em_flight_queue", "queued"}, {"em_flight_send", "sending"},
		{"em_flight_sent", "sent"}, {"em_flight_delay", "delayed"}, {"em_flight_fail", "failed"},
	} {
		if _, err := pool.Exec(context.Background(),
			`INSERT INTO emails (id, project_id, status, sender, subject) VALUES ($1, $2, $3, 'a@mail.example', 'flight')`,
			tc[0], projectID, tc[1]); err != nil {
			t.Fatal(err)
		}
	}

	rec := jsonRequest(t, r, "GET", "/v1/emails?status=in_flight", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("in_flight list: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Data []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("list json: %v (%s)", err, rec.Body)
	}
	if len(list.Data) != 3 {
		t.Fatalf("in_flight rows = %d, want 3 scheduled/queued/sending (%s)", len(list.Data), rec.Body)
	}
	for _, e := range list.Data {
		if e.Status != "scheduled" && e.Status != "queued" && e.Status != "sending" {
			t.Fatalf("in_flight row %s has status %s", e.ID, e.Status)
		}
	}
	// Counts still ignore the status filter and carry the derived key.
	if got := statusCounts(t, rec); got["in_flight"] != 3 || got["sent"] != 1 || got["delayed"] != 1 {
		t.Fatalf("in_flight counts = %v, want in_flight/sent/delayed 3/1/1", got)
	}
}

func TestListInboundStatusCounts(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	key := projectAndKey(t, d)
	r := New(d)

	pushInboundForFilter(t, r, key, "billing@in.acme.test",
		[]byte("From: Morgan Diaz <morgan.diaz@example.net>\r\nTo: billing@in.acme.test\r\nSubject: Count bait one\r\nDate: Tue, 09 Dec 2026 10:00:00 +0000\r\nMessage-ID: <count-one@example.net>\r\n\r\none\r\n"))
	pushInboundForFilter(t, r, key, "billing@in.acme.test",
		[]byte("From: ops@other.example\r\nTo: billing@in.acme.test\r\nSubject: Count bait two\r\nDate: Tue, 09 Dec 2026 11:00:00 +0000\r\nMessage-ID: <count-two@example.net>\r\n\r\ntwo\r\n"))

	sum := func(m map[string]int) int {
		n := 0
		for _, c := range m {
			n += c
		}
		return n
	}
	// The status filter itself is ignored for counts; from is respected.
	if got := statusCounts(t, jsonRequest(t, r, "GET", "/v1/inbound?status=failed&from=morgan.diaz@example.net", key, nil, nil)); sum(got) != 1 {
		t.Fatalf("from-filtered counts total = %d, want 1 (%v)", sum(got), got)
	}
	if got := statusCounts(t, jsonRequest(t, r, "GET", "/v1/inbound", key, nil, nil)); sum(got) != 2 {
		t.Fatalf("unfiltered counts total = %d, want 2 (%v)", sum(got), got)
	}
}
