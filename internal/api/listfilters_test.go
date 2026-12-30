package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func filterIDs(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("list json: %v (%s)", err, rec.Body)
	}
	ids := make([]string, 0, len(list.Data))
	for _, row := range list.Data {
		ids = append(ids, row.ID)
	}
	return ids
}

func sendFrom(t *testing.T, h http.Handler, key, from, subject string) string {
	t.Helper()
	rec := jsonRequest(t, h, "POST", "/v1/emails", key, map[string]any{
		"from": from, "to": []string{"rcpt@example.com"}, "subject": subject, "text": "body",
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send %s: %d %s", subject, rec.Code, rec.Body)
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.ID == "" {
		t.Fatalf("send %s response %q", subject, rec.Body)
	}
	return out.ID
}

func TestListEmailsFromAndDomainFilters(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	ensureTestDomain(t, d, projectIDBySlug(t, d, "acme"), "mail.acme.test")
	ensureTestDomain(t, d, projectIDBySlug(t, d, "acme"), "other.example")
	r := New(d)

	acme := sendFrom(t, r, key, "Acme Billing <billing@mail.acme.test>", "Acme sender")
	ops := sendFrom(t, r, key, "Ops <ops@other.example>", "Ops sender")
	bare := sendFrom(t, r, key, "alerts@other.example", "Bare sender")

	cases := []struct {
		query string
		want  []string
	}{
		{"domain=mail.acme.test", []string{acme}},
		{"domain=MAIL.ACME.TEST", []string{acme}},
		{"domain=other.example", []string{bare, ops}},
		{"from=billing@mail.acme.test", []string{acme}},
		{"from=BILLING@MAIL.ACME.TEST", []string{acme}},
		{"from=alerts@other.example", []string{bare}},
		{"from=ops@other.example&domain=other.example", []string{ops}},
		{"from=ops@other.example&domain=mail.acme.test", nil},
		{"from=billing@mail.acme.tes", nil},
		{"domain=absent.example", nil},
	}
	for _, tc := range cases {
		got := filterIDs(t, jsonRequest(t, r, "GET", "/v1/emails?"+tc.query, key, nil, nil))
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Fatalf("?%s rows %v, want %v", tc.query, got, tc.want)
		}
	}

	bearer := map[string]string{"Authorization": "Bearer " + key}
	for _, path := range []string{
		"/v1/emails?from=not-an-address",
		"/v1/emails?domain=bad%20domain.example",
		"/v1/emails?domain=other%40example.com",
	} {
		rec, body := do(t, r, "GET", path, bearer)
		if rec.Code != http.StatusBadRequest || body.Error.Code != "invalid_filter" {
			t.Fatalf("%s: %d %q, want 400 invalid_filter", path, rec.Code, body.Error.Code)
		}
	}
}

func pushInboundForFilter(t *testing.T, h http.Handler, key, rcpt string, raw []byte) string {
	t.Helper()
	req := httptest.NewRequest("POST", "/v1/inbound", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "message/rfc822")
	req.Header.Set("X-Herald-Rcpt-To", rcpt)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("inbound accept: %d %s", rec.Code, rec.Body)
	}
	var accepted struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil || accepted.ID == "" {
		t.Fatalf("accept response %q", rec.Body)
	}
	return accepted.ID
}

func TestListInboundFromToAndDomainFilters(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	morgan := pushInboundForFilter(t, r, key, "billing@in.acme.test",
		[]byte("From: Morgan Diaz <morgan.diaz@example.net>\r\nTo: billing@in.acme.test\r\nSubject: Filter bait one\r\nDate: Tue, 09 Dec 2026 10:00:00 +0000\r\nMessage-ID: <filter-one@example.net>\r\n\r\none\r\n"))
	ops := pushInboundForFilter(t, r, key, "envelope-only@example.org",
		[]byte("From: ops@other.example\r\nTo: someone@in.acme.test\r\nSubject: Filter bait two\r\nDate: Tue, 09 Dec 2026 11:00:00 +0000\r\nMessage-ID: <filter-two@example.net>\r\n\r\ntwo\r\n"))

	cases := []struct {
		query string
		want  []string
	}{
		{"from=morgan.diaz@example.net", []string{morgan}},
		{"from=MORGAN.DIAZ@EXAMPLE.NET", []string{morgan}},
		{"from=ops@other.example", []string{ops}},
		{"to=billing@in.acme.test", []string{morgan}},
		{"to=someone@in.acme.test", []string{ops}},
		{"to=envelope-only@example.org", []string{ops}},
		{"from=morgan.diaz@example.net&to=someone@in.acme.test", nil},
		{"domain=example.net", []string{morgan}},
		{"domain=EXAMPLE.NET", []string{morgan}},
		{"domain=other.example", []string{ops}},
		{"from=ops@other.example&domain=other.example", []string{ops}},
		{"from=ops@other.example&domain=example.net", nil},
		{"domain=absent.example", nil},
		{"from=morgan.diaz@example.ne", nil},
		{"to=absent@in.acme.test", nil},
	}
	for _, tc := range cases {
		got := filterIDs(t, jsonRequest(t, r, "GET", "/v1/inbound?"+tc.query, key, nil, nil))
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Fatalf("?%s rows %v, want %v", tc.query, got, tc.want)
		}
	}

	bearer := map[string]string{"Authorization": "Bearer " + key}
	for _, path := range []string{
		"/v1/inbound?from=not-an-address",
		"/v1/inbound?to=not-an-address",
		"/v1/inbound?domain=bad%20domain.example",
		"/v1/inbound?domain=other%40example.com",
	} {
		rec, body := do(t, r, "GET", path, bearer)
		if rec.Code != http.StatusBadRequest || body.Error.Code != "invalid_filter" {
			t.Fatalf("%s: %d %q, want 400 invalid_filter", path, rec.Code, body.Error.Code)
		}
	}
}
