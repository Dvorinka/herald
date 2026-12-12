package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type dmarcReportTestRow struct {
	ID                    string              `json:"id"`
	Domain                string              `json:"domain"`
	OrgName               string              `json:"org_name"`
	ReportID              string              `json:"report_id"`
	Messages              int64               `json:"messages"`
	SPFPass               int64               `json:"spf_pass"`
	DKIMPass              int64               `json:"dkim_pass"`
	Aligned               int64               `json:"aligned"`
	DispositionNone       int64               `json:"disposition_none"`
	DispositionQuarantine int64               `json:"disposition_quarantine"`
	DispositionReject     int64               `json:"disposition_reject"`
	Records               []store.DmarcRecord `json:"records"`
}

type dmarcListTestBody struct {
	Data       []dmarcReportTestRow `json:"data"`
	NextCursor *string              `json:"next_cursor"`
}

type dmarcSummaryTestBody struct {
	Range   *string   `json:"range"`
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	Domains []struct {
		Domain                string `json:"domain"`
		Reports               int    `json:"reports"`
		Messages              int64  `json:"messages"`
		SPFPass               int64  `json:"spf_pass"`
		DKIMPass              int64  `json:"dkim_pass"`
		Aligned               int64  `json:"aligned"`
		DispositionNone       int64  `json:"disposition_none"`
		DispositionQuarantine int64  `json:"disposition_quarantine"`
		DispositionReject     int64  `json:"disposition_reject"`
		TopFailingSources     []struct {
			SourceIP   string `json:"source_ip"`
			HeaderFrom string `json:"header_from"`
			Messages   int64  `json:"messages"`
		} `json:"top_failing_sources"`
	} `json:"domains"`
}

func seedDmarcReport(t *testing.T, d Deps, projectID, domain, org, reportID string, start, end time.Time, records []store.DmarcRecord) {
	t.Helper()
	inserted, err := d.Store.InsertDmarcReport(context.Background(), store.DmarcReport{
		ProjectID: projectID, Domain: domain, OrgName: org, ReportID: reportID,
		PeriodStart: start, PeriodEnd: end,
		Policy:  map[string]string{"domain": domain, "p": "quarantine"},
		Records: records,
	})
	if err != nil || !inserted {
		t.Fatalf("seed dmarc %s/%s: inserted=%v err=%v", org, reportID, inserted, err)
	}
}

func getDmarcList(t *testing.T, h http.Handler, path, key string) (int, *httptest.ResponseRecorder, dmarcListTestBody) {
	t.Helper()
	rec := jsonRequest(t, h, "GET", path, key, nil, nil)
	var body dmarcListTestBody
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("dmarc list json: %v (%s)", err, rec.Body)
		}
	}
	return rec.Code, rec, body
}

func TestDmarcReportsListAndSummary(t *testing.T) {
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
	seedDmarcReport(t, d, p.ID, "example.com", "Google LLC", "g-1", recent, recent.AddDate(0, 0, 1), []store.DmarcRecord{
		{Count: 42, SourceIP: "203.0.113.10", EnvelopeFrom: "example.com", HeaderFrom: "example.com", SPF: "pass", DKIM: "pass", Disposition: "none", Policy: "quarantine"},
		{Count: 3, SourceIP: "198.51.100.99", HeaderFrom: "example.com", SPF: "fail", DKIM: "fail", Disposition: "quarantine", Policy: "quarantine"},
		{Count: 2, SourceIP: "198.51.100.99", HeaderFrom: "example.com", SPF: "fail", DKIM: "fail", Disposition: "reject", Policy: "quarantine"},
		{Count: 5, SourceIP: "192.0.2.7", HeaderFrom: "example.com", SPF: "pass", DKIM: "fail", Disposition: "none", Policy: "quarantine"},
	})
	seedDmarcReport(t, d, p.ID, "other.example", "Yahoo Inc.", "y-1", recent, recent.AddDate(0, 0, 1), []store.DmarcRecord{
		{Count: 10, SourceIP: "203.0.113.55", HeaderFrom: "other.example", SPF: "fail", DKIM: "pass", Disposition: "none", Policy: "reject"},
	})
	old := now.AddDate(0, 0, -40)
	seedDmarcReport(t, d, p.ID, "example.com", "Google LLC", "g-old", old, old.AddDate(0, 0, 1), []store.DmarcRecord{
		{Count: 99, SourceIP: "203.0.113.1", HeaderFrom: "example.com", SPF: "pass", DKIM: "pass", Disposition: "none", Policy: "quarantine"},
	})
	seedDmarcReport(t, d, other.ID, "example.com", "Google LLC", "g-other", recent, recent.AddDate(0, 0, 1), []store.DmarcRecord{
		{Count: 7, SourceIP: "203.0.113.2", HeaderFrom: "example.com", SPF: "pass", DKIM: "pass", Disposition: "none", Policy: "quarantine"},
	})

	r := New(d)

	// List: all three of this project's reports, newest ingest first.
	code, _, list := getDmarcList(t, r, "/v1/dmarc/reports", key)
	if code != http.StatusOK || len(list.Data) != 3 || list.NextCursor != nil {
		t.Fatalf("list code=%d rows=%d next=%v", code, len(list.Data), list.NextCursor)
	}
	first := list.Data[0]
	// Ingest order: g-1 was seeded first only if ids sort by insertion; rows
	// are id DESC, so find the g-1 row by report_id instead of assuming.
	var g1 *dmarcReportTestRow
	for i := range list.Data {
		if list.Data[i].ReportID == "g-1" {
			g1 = &list.Data[i]
		}
	}
	if g1 == nil {
		t.Fatalf("g-1 row missing in %+v", list.Data)
	}
	if g1.Messages != 52 || g1.SPFPass != 47 || g1.DKIMPass != 42 || g1.Aligned != 47 ||
		g1.DispositionNone != 47 || g1.DispositionQuarantine != 3 || g1.DispositionReject != 2 {
		t.Fatalf("g-1 totals %+v, want messages=52 spf=47 dkim=42 aligned=47 none=47 quar=3 reject=2", g1)
	}
	if len(g1.Records) != 4 || g1.Records[0].SourceIP != "203.0.113.10" {
		t.Fatalf("g-1 records %+v", g1.Records)
	}
	_ = first

	// Domain filter is case-insensitive and exact.
	code, _, list = getDmarcList(t, r, "/v1/dmarc/reports?domain=EXAMPLE.com", key)
	if code != http.StatusOK || len(list.Data) != 2 {
		t.Fatalf("domain list code=%d rows=%d, want 2", code, len(list.Data))
	}

	// Period overlap: a window covering only the last 7 days drops g-old.
	from := now.AddDate(0, 0, -7).Format(time.RFC3339)
	code, _, list = getDmarcList(t, r, fmt.Sprintf("/v1/dmarc/reports?from=%s", from), key)
	if code != http.StatusOK || len(list.Data) != 2 {
		t.Fatalf("from list code=%d rows=%d, want 2", code, len(list.Data))
	}

	// Cursor pagination.
	code, _, page1 := getDmarcList(t, r, "/v1/dmarc/reports?limit=2", key)
	if code != http.StatusOK || len(page1.Data) != 2 || page1.NextCursor == nil {
		t.Fatalf("page1 code=%d rows=%d next=%v", code, len(page1.Data), page1.NextCursor)
	}
	code, _, page2 := getDmarcList(t, r, fmt.Sprintf("/v1/dmarc/reports?limit=2&cursor=%s", *page1.NextCursor), key)
	if code != http.StatusOK || len(page2.Data) != 1 || page2.NextCursor != nil {
		t.Fatalf("page2 code=%d rows=%d next=%v", code, len(page2.Data), page2.NextCursor)
	}
	if page1.Data[0].ID == page2.Data[0].ID {
		t.Fatal("pages overlap")
	}
	code, _, _ = getDmarcList(t, r, "/v1/dmarc/reports?cursor=dmr_nonexistent", key)
	if code != http.StatusBadRequest {
		t.Fatalf("bad cursor code=%d, want 400", code)
	}
	code, _, _ = getDmarcList(t, r, "/v1/dmarc/reports?from=not-a-date", key)
	if code != http.StatusBadRequest {
		t.Fatalf("bad from code=%d, want 400", code)
	}
	code, _, _ = getDmarcList(t, r, fmt.Sprintf("/v1/dmarc/reports?from=%s&to=%s", now.Format(time.RFC3339), recent.Format(time.RFC3339)), key)
	if code != http.StatusBadRequest {
		t.Fatalf("inverted window code=%d, want 400", code)
	}

	// Summary over 30d: both domains; example.com aligned excludes g-old
	// (40d) and the other project's g-other is invisible here.
	rec := jsonRequest(t, r, "GET", "/v1/dmarc/summary?range=30d", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("summary code=%d body=%s", rec.Code, rec.Body)
	}
	var sum dmarcSummaryTestBody
	if err := json.Unmarshal(rec.Body.Bytes(), &sum); err != nil {
		t.Fatal(err)
	}
	if sum.Range == nil || *sum.Range != "30d" || len(sum.Domains) != 2 {
		t.Fatalf("summary range=%v domains=%d", sum.Range, len(sum.Domains))
	}
	if sum.Domains[0].Domain != "example.com" || sum.Domains[1].Domain != "other.example" {
		t.Fatalf("summary order %q %q", sum.Domains[0].Domain, sum.Domains[1].Domain)
	}
	ex := sum.Domains[0]
	if ex.Reports != 1 || ex.Messages != 52 || ex.Aligned != 47 || ex.SPFPass != 47 || ex.DKIMPass != 42 ||
		ex.DispositionQuarantine != 3 || ex.DispositionReject != 2 {
		t.Fatalf("example.com summary %+v", ex)
	}
	if len(ex.TopFailingSources) != 1 || ex.TopFailingSources[0].SourceIP != "198.51.100.99" || ex.TopFailingSources[0].Messages != 5 {
		t.Fatalf("top failing %+v, want 198.51.100.99 with 5 unaligned", ex.TopFailingSources)
	}
	otherSum := sum.Domains[1]
	if otherSum.Messages != 10 || otherSum.Aligned != 10 || len(otherSum.TopFailingSources) != 0 {
		t.Fatalf("other.example summary %+v", otherSum)
	}

	// Explicit window overrides range; 24h window still catches yesterday's
	// period by overlap.
	rec = jsonRequest(t, r, "GET", "/v1/dmarc/summary?range=24h&domain=example.com", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("summary 24h code=%d", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sum); err != nil {
		t.Fatal(err)
	}
	if len(sum.Domains) != 1 || sum.Domains[0].Domain != "example.com" {
		t.Fatalf("summary 24h domains=%+v", sum.Domains)
	}

	// Bad range and a send-only key.
	rec = jsonRequest(t, r, "GET", "/v1/dmarc/summary?range=90d", key, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad range code=%d, want 400", rec.Code)
	}
	rec = jsonRequest(t, r, "GET", "/v1/dmarc/reports", sendKey, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("send-key list code=%d, want 403", rec.Code)
	}

	// The other project sees only its own report.
	code, _, list = getDmarcList(t, r, "/v1/dmarc/reports", otherKey)
	if code != http.StatusOK || len(list.Data) != 1 || list.Data[0].ReportID != "g-other" {
		t.Fatalf("other project list code=%d rows=%+v", code, list.Data)
	}
}
