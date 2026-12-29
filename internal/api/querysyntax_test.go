package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestListEmailsProviderSubjectAndIDFilters(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	ensureTestDomain(t, d, projectIDBySlug(t, d, "acme"), "mail.acme.test")
	ensureTestDomain(t, d, projectIDBySlug(t, d, "acme"), "other.example")
	r := New(d)

	invoice := sendFrom(t, r, key, "billing@mail.acme.test", "Invoice INV-1 due")
	receipt := sendFrom(t, r, key, "billing@mail.acme.test", "Receipt for INV-1")
	other := sendFrom(t, r, key, "ops@other.example", "Ops digest")

	// Only the invoice has reached a provider; the rest are still queued.
	if err := d.Store.MarkEmailSent(context.Background(), invoice, "smtp", "sink-1", "250 Ok sink-1"); err != nil {
		t.Fatalf("mark sent: %v", err)
	}

	cases := []struct {
		query string
		want  []string
	}{
		{"provider=smtp", []string{invoice}},
		{"provider=SMTP", []string{invoice}},
		{"provider=ses", nil},
		{"subject=invoice", []string{invoice}},
		{"subject=INV-1", []string{receipt, invoice}},
		{"subject=absent", nil},
		{"provider=smtp&subject=invoice", []string{invoice}},
		{"provider=smtp&subject=receipt", nil},
		{"id=" + other, []string{other}},
		{"id=em_00000000000000000000000", nil},
	}
	for _, tc := range cases {
		got := filterIDs(t, jsonRequest(t, r, "GET", "/v1/emails?"+tc.query, key, nil, nil))
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Fatalf("?%s rows %v, want %v", tc.query, got, tc.want)
		}
	}

	bearer := map[string]string{"Authorization": "Bearer " + key}
	rec, body := do(t, r, "GET", "/v1/emails?provider=bad%20name", bearer)
	if rec.Code != http.StatusBadRequest || body.Error.Code != "invalid_filter" {
		t.Fatalf("provider with space: %d %q, want 400 invalid_filter", rec.Code, body.Error.Code)
	}
}

func TestListEmailsAPIKeyFilter(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	project, firstKey, firstPlain, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	ensureTestDomain(t, d, project.ID, "mail.acme.test")
	secondKey, secondPlain, err := d.Store.CreateAPIKey(ctx, project.ID, "Batch sender", []apikey.Scope{apikey.Send, apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	firstSend := sendFrom(t, r, firstPlain, "billing@mail.acme.test", "First sender")
	secondSend := sendFrom(t, r, secondPlain, "billing@mail.acme.test", "Second sender")

	cases := []struct {
		query string
		want  []string
	}{
		{"api_key_id=" + firstKey.ID, []string{firstSend}},
		{"api_key_id=" + secondKey.ID, []string{secondSend}},
		{"api_key_id=ak_doesnotexist", nil},
		{"api_key_id=" + secondKey.ID + "&from=billing@mail.acme.test", []string{secondSend}},
		{"api_key_id=" + firstKey.ID + "&subject=Second", nil},
	}
	for _, tc := range cases {
		got := filterIDs(t, jsonRequest(t, r, "GET", "/v1/emails?"+tc.query, firstPlain, nil, nil))
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Fatalf("?%s rows %v, want %v", tc.query, got, tc.want)
		}
	}

	bearer := map[string]string{"Authorization": "Bearer " + firstPlain}
	for _, path := range []string{"/v1/emails?api_key_id=", "/v1/emails?api_key_id=bad%20id"} {
		rec, body := do(t, r, "GET", path, bearer)
		if rec.Code != http.StatusBadRequest || body.Error.Code != "invalid_filter" {
			t.Fatalf("%s: %d %q, want 400 invalid_filter", path, rec.Code, body.Error.Code)
		}
	}
}

func TestListInboundSubjectDateAndQFilters(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	morgan := pushInboundForFilter(t, r, key, "billing@in.acme.test",
		[]byte("From: Morgan Diaz <morgan.diaz@example.net>\r\nTo: billing@in.acme.test\r\nSubject: Invoice INV-7\r\nDate: Tue, 09 Dec 2026 10:00:00 +0000\r\nMessage-ID: <qs-one@example.net>\r\n\r\nhi\r\n"))
	ops := pushInboundForFilter(t, r, key, "envelope-only@example.org",
		[]byte("From: ops@other.example\r\nTo: someone@in.acme.test\r\nSubject: Weekly digest\r\nDate: Tue, 09 Dec 2026 11:00:00 +0000\r\nMessage-ID: <qs-two@example.net>\r\n\r\nhi\r\n"))

	cases := []struct {
		query string
		want  []string
	}{
		{"subject=invoice", []string{morgan}},
		{"subject=INV-7", []string{morgan}},
		{"q=morgan", []string{morgan}},
		{"q=billing@in.acme.test", []string{morgan}},
		{"q=envelope-only@example.org", []string{ops}},
		{"after=2000-01-01", []string{ops, morgan}},
		{"after=2999-01-01", nil},
		{"before=2999-01-01", []string{ops, morgan}},
		{"before=2000-01-01", nil},
		{"q=invoice&from=ops@other.example", nil},
		{"q=digest&from=ops@other.example", []string{ops}},
	}
	for _, tc := range cases {
		got := filterIDs(t, jsonRequest(t, r, "GET", "/v1/inbound?"+tc.query, key, nil, nil))
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Fatalf("?%s rows %v, want %v", tc.query, got, tc.want)
		}
	}

	bearer := map[string]string{"Authorization": "Bearer " + key}
	for _, path := range []string{"/v1/inbound?after=not-a-date", "/v1/inbound?before=2026-13-40"} {
		rec, body := do(t, r, "GET", path, bearer)
		if rec.Code != http.StatusBadRequest || body.Error.Code != "invalid_filter" {
			t.Fatalf("%s: %d %q, want 400 invalid_filter", path, rec.Code, body.Error.Code)
		}
	}
}
