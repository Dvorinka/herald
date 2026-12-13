package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func intPtr(v int) *int { return &v }

type tlsrptReportTestRow struct {
	ID                   string                `json:"id"`
	PolicyDomain         string                `json:"policy_domain"`
	OrgName              string                `json:"org_name"`
	ReportID             string                `json:"report_id"`
	PolicyString         []string              `json:"policy_string"`
	FailureCount         int                   `json:"failure_count"`
	FailuresByResultType map[string]int        `json:"failures_by_result_type"`
	Failures             []store.TlsrptFailure `json:"failures"`
	InboundID            *string               `json:"inbound_id"`
}

type tlsrptListTestBody struct {
	Data       []tlsrptReportTestRow `json:"data"`
	NextCursor *string               `json:"next_cursor"`
}

func seedTlsrptReport(t *testing.T, d Deps, projectID, domain, org, reportID string, start, end time.Time, failures []store.TlsrptFailure) {
	t.Helper()
	inserted, err := d.Store.InsertTlsrptReport(context.Background(), store.TlsrptReport{
		ProjectID: projectID, PolicyDomain: domain, OrgName: org, ReportID: reportID,
		PeriodStart: start, PeriodEnd: end,
		PolicyString: []string{"v=TLSRPTv1; rua=mailto:tlsrpt@" + domain},
		Failures:     failures,
	})
	if err != nil || !inserted {
		t.Fatalf("seed tlsrpt %s/%s: inserted=%v err=%v", org, reportID, inserted, err)
	}
}

func getTlsrptList(t *testing.T, h http.Handler, path, key string) (int, *httptest.ResponseRecorder, tlsrptListTestBody) {
	t.Helper()
	rec := jsonRequest(t, h, "GET", path, key, nil, nil)
	var body tlsrptListTestBody
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("tlsrpt list json: %v (%s)", err, rec.Body)
		}
	}
	return rec.Code, rec, body
}

// seedMtaStsDomain creates a domain through the store and sets its
// receiving switch and MTA-STS mode directly, returning its id.
func seedMtaStsDomain(t *testing.T, d Deps, projectID, name string, receiving bool, mode string) string {
	t.Helper()
	ctx := context.Background()
	dom, err := d.Store.CreateDomain(ctx, projectID, name, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.UpdateDomainFlags(ctx, projectID, dom.ID, true, receiving, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	if mode != "off" {
		if _, err := d.Store.SetDomainMtaStsMode(ctx, projectID, dom.ID, mode, store.EventActor{}); err != nil {
			t.Fatal(err)
		}
	}
	return dom.ID
}

func TestTlsrptReportsList(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	p, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	other, _, otherKey, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, _, sendKey, err := d.Store.CreateProject(ctx, "initech", "Initech", []apikey.Scope{apikey.Send})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	recent := now.AddDate(0, 0, -1)
	seedTlsrptReport(t, d, p.ID, "example.com", "Google LLC", "g-1", recent, recent.AddDate(0, 0, 1), []store.TlsrptFailure{
		{SendingMTAIP: "203.0.113.10", ReceivingMTAIP: "198.51.100.20", MXHost: "mx1.mail.example.com", ReceivingMXPort: intPtr(25), ResultType: "starttls-received"},
		{SendingMTAIP: "203.0.113.10", ReceivingMTAIP: "198.51.100.20", MXHost: "mx1.mail.example.com", ResultType: "starttls-received"},
		{SendingMTAIP: "203.0.113.99", ReceivingMTAIP: "198.51.100.20", MXHost: "mx2.mail.example.com", ResultType: "tlsa-invalid"},
	})
	seedTlsrptReport(t, d, p.ID, "other.example", "Microsoft Corporation", "m-1", recent, recent.AddDate(0, 0, 1), []store.TlsrptFailure{
		{SendingMTAIP: "192.0.2.5", ReceivingMTAIP: "198.51.100.20", MXHost: "mx.other.example", ResultType: "cert-expired"},
	})
	old := now.AddDate(0, 0, -40)
	seedTlsrptReport(t, d, p.ID, "example.com", "Google LLC", "g-old", old, old.AddDate(0, 0, 1), []store.TlsrptFailure{
		{SendingMTAIP: "203.0.113.1", ReceivingMTAIP: "198.51.100.20", MXHost: "mx1.mail.example.com", ResultType: "starttls-received"},
	})
	seedTlsrptReport(t, d, other.ID, "example.com", "Google LLC", "g-other", recent, recent.AddDate(0, 0, 1), []store.TlsrptFailure{
		{SendingMTAIP: "203.0.113.2", ReceivingMTAIP: "198.51.100.20", MXHost: "mx1.mail.example.com", ResultType: "starttls-received"},
	})

	r := New(d)

	code, _, list := getTlsrptList(t, r, "/v1/tlsrpt/reports", key)
	if code != http.StatusOK || len(list.Data) != 3 || list.NextCursor != nil {
		t.Fatalf("list code=%d rows=%d next=%v", code, len(list.Data), list.NextCursor)
	}
	var g1 *tlsrptReportTestRow
	for i := range list.Data {
		if list.Data[i].ReportID == "g-1" {
			g1 = &list.Data[i]
		}
	}
	if g1 == nil {
		t.Fatalf("g-1 row missing in %+v", list.Data)
	}
	if g1.PolicyDomain != "example.com" || g1.OrgName != "Google LLC" || g1.FailureCount != 3 ||
		g1.FailuresByResultType["starttls-received"] != 2 || g1.FailuresByResultType["tlsa-invalid"] != 1 ||
		len(g1.Failures) != 3 || len(g1.PolicyString) != 1 {
		t.Fatalf("g-1 row %+v, want failure_count=3 {starttls-received:2 tlsa-invalid:1}", g1)
	}
	if g1.Failures[0].ReceivingMXPort == nil || *g1.Failures[0].ReceivingMXPort != 25 || g1.Failures[1].ReceivingMXPort != nil {
		t.Fatalf("g-1 failure ports %+v", g1.Failures)
	}

	// Domain filter is case-insensitive and exact.
	code, _, list = getTlsrptList(t, r, "/v1/tlsrpt/reports?domain=EXAMPLE.com", key)
	if code != http.StatusOK || len(list.Data) != 2 {
		t.Fatalf("domain list code=%d rows=%d, want 2", code, len(list.Data))
	}

	// Period overlap: a window covering only the last 7 days drops g-old.
	from := now.AddDate(0, 0, -7).Format(time.RFC3339)
	code, _, list = getTlsrptList(t, r, fmt.Sprintf("/v1/tlsrpt/reports?from=%s", from), key)
	if code != http.StatusOK || len(list.Data) != 2 {
		t.Fatalf("from list code=%d rows=%d, want 2", code, len(list.Data))
	}

	// Cursor pagination.
	code, _, page1 := getTlsrptList(t, r, "/v1/tlsrpt/reports?limit=2", key)
	if code != http.StatusOK || len(page1.Data) != 2 || page1.NextCursor == nil {
		t.Fatalf("page1 code=%d rows=%d next=%v", code, len(page1.Data), page1.NextCursor)
	}
	code, _, page2 := getTlsrptList(t, r, fmt.Sprintf("/v1/tlsrpt/reports?limit=2&cursor=%s", *page1.NextCursor), key)
	if code != http.StatusOK || len(page2.Data) != 1 || page2.NextCursor != nil {
		t.Fatalf("page2 code=%d rows=%d next=%v", code, len(page2.Data), page2.NextCursor)
	}
	if page1.Data[0].ID == page2.Data[0].ID {
		t.Fatal("pages overlap")
	}
	code, _, _ = getTlsrptList(t, r, "/v1/tlsrpt/reports?cursor=tlr_nonexistent", key)
	if code != http.StatusBadRequest {
		t.Fatalf("bad cursor code=%d, want 400", code)
	}
	code, _, _ = getTlsrptList(t, r, "/v1/tlsrpt/reports?from=not-a-date", key)
	if code != http.StatusBadRequest {
		t.Fatalf("bad from code=%d, want 400", code)
	}
	code, _, _ = getTlsrptList(t, r, fmt.Sprintf("/v1/tlsrpt/reports?from=%s&to=%s", now.Format(time.RFC3339), recent.Format(time.RFC3339)), key)
	if code != http.StatusBadRequest {
		t.Fatalf("inverted window code=%d, want 400", code)
	}

	rec := jsonRequest(t, r, "GET", "/v1/tlsrpt/reports", sendKey, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("send-key list code=%d, want 403", rec.Code)
	}

	code, _, list = getTlsrptList(t, r, "/v1/tlsrpt/reports", otherKey)
	if code != http.StatusOK || len(list.Data) != 1 || list.Data[0].ReportID != "g-other" {
		t.Fatalf("other project list code=%d rows=%+v", code, list.Data)
	}
}

func TestMtaStsPolicyEndpoint(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	p, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, _, sendKey, err := d.Store.CreateProject(ctx, "initech", "Initech", []apikey.Scope{apikey.Send})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	receivingID := seedMtaStsDomain(t, d, p.ID, "mail.example.com", true, "off")
	testingID := seedMtaStsDomain(t, d, p.ID, "testing.example.com", true, "testing")
	enforceID := seedMtaStsDomain(t, d, p.ID, "enforce.example.com", true, "enforce")
	sendingOnlyID := seedMtaStsDomain(t, d, p.ID, "send.example.com", false, "enforce")

	// Mode off publishes no policy.
	rec := jsonRequest(t, r, "GET", "/v1/domains/"+receivingID+"/mta-sts.txt", key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("off code=%d body=%s, want 404", rec.Code, rec.Body)
	}
	var ebody errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &ebody); err != nil || ebody.Error.Code != "not_found" {
		t.Fatalf("off error=%+v body=%s, want not_found", ebody, rec.Body)
	}

	// Testing and enforce render the RFC 8461 shape.
	for _, tc := range []struct{ id, mode, name string }{
		{testingID, "testing", "testing.example.com"},
		{enforceID, "enforce", "enforce.example.com"},
	} {
		id, mode, name := tc.id, tc.mode, tc.name
		rec = jsonRequest(t, r, "GET", "/v1/domains/"+id+"/mta-sts.txt", key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s code=%d body=%s, want 200", mode, rec.Code, rec.Body)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
			t.Fatalf("%s content-type=%q, want text/plain", mode, ct)
		}
		want := "v=STSv1\nmode: " + mode + "\nmx: *." + name + "\nmax_age: 604800\n"
		if rec.Body.String() != want {
			t.Fatalf("%s body=%q, want %q", mode, rec.Body.String(), want)
		}
	}

	// A sending-only domain is gated even with a mode set.
	rec = jsonRequest(t, r, "GET", "/v1/domains/"+sendingOnlyID+"/mta-sts.txt", key, nil, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("sending-only code=%d body=%s, want 409", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ebody); err != nil || ebody.Error.Code != "domain_not_receiving" {
		t.Fatalf("sending-only error=%+v body=%s, want domain_not_receiving", ebody, rec.Body)
	}

	// Unknown domain and a send-only key.
	rec = jsonRequest(t, r, "GET", "/v1/domains/dom_nope/mta-sts.txt", key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown code=%d, want 404", rec.Code)
	}
	rec = jsonRequest(t, r, "GET", "/v1/domains/"+enforceID+"/mta-sts.txt", sendKey, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("send-key code=%d, want 403", rec.Code)
	}
}

func TestUpdateDomainMtaStsMode(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	p, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, _, readKey, err := d.Store.CreateProject(ctx, "initech", "Initech", []apikey.Scope{apikey.Read})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	id := seedMtaStsDomain(t, d, p.ID, "mail.example.com", true, "off")

	// A fresh domain reports the off default.
	rec := jsonRequest(t, r, "GET", "/v1/domains", key, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mta_sts_mode":"off"`) {
		t.Fatalf("list code=%d body=%s, want mta_sts_mode off", rec.Code, rec.Body)
	}

	// PATCH sets the mode and the response carries it.
	rec = jsonRequest(t, r, "PATCH", "/v1/domains/"+id, key, map[string]any{"mta_sts_mode": "testing"}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mta_sts_mode":"testing"`) {
		t.Fatalf("patch testing code=%d body=%s", rec.Code, rec.Body)
	}
	stored, err := d.Store.GetDomain(ctx, p.ID, id)
	if err != nil || stored.MtaStsMode != "testing" {
		t.Fatalf("stored mode=%q err=%v, want testing", stored.MtaStsMode, err)
	}
	// The policy endpoint now serves it.
	rec = jsonRequest(t, r, "GET", "/v1/domains/"+id+"/mta-sts.txt", key, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "mode: testing") {
		t.Fatalf("policy after patch code=%d body=%s", rec.Code, rec.Body)
	}

	// An unrelated PATCH keeps the mode.
	rec = jsonRequest(t, r, "PATCH", "/v1/domains/"+id, key, map[string]any{"sending": false}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mta_sts_mode":"testing"`) {
		t.Fatalf("patch sending code=%d body=%s, want mode kept", rec.Code, rec.Body)
	}

	// Bad values are refused: unknown enum, wrong type, and null.
	for _, body := range []map[string]any{
		{"mta_sts_mode": "strict"},
		{"mta_sts_mode": true},
		{"mta_sts_mode": nil},
	} {
		rec = jsonRequest(t, r, "PATCH", "/v1/domains/"+id, key, body, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("patch %v code=%d body=%s, want 400", body, rec.Code, rec.Body)
		}
	}

	// PATCH requires admin scope.
	rec = jsonRequest(t, r, "PATCH", "/v1/domains/"+id, readKey, map[string]any{"mta_sts_mode": "enforce"}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("read-key patch code=%d, want 403", rec.Code)
	}
	stored, err = d.Store.GetDomain(ctx, p.ID, id)
	if err != nil || stored.MtaStsMode != "testing" {
		t.Fatalf("after refused patches mode=%q err=%v, want testing", stored.MtaStsMode, err)
	}
}
