package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type statsTestResponse struct {
	Range  string `json:"range"`
	Totals struct {
		Sent       int `json:"sent"`
		Delivered  int `json:"delivered"`
		Bounced    int `json:"bounced"`
		Complained int `json:"complained"`
		Failed     int `json:"failed"`
		Suppressed int `json:"suppressed"`
		Opened     int `json:"opened"`
		Clicked    int `json:"clicked"`
	} `json:"totals"`
	Received int `json:"received"`
	Groups   []struct {
		Key    string `json:"key"`
		Totals struct {
			Sent       int `json:"sent"`
			Delivered  int `json:"delivered"`
			Bounced    int `json:"bounced"`
			Complained int `json:"complained"`
			Failed     int `json:"failed"`
			Suppressed int `json:"suppressed"`
		} `json:"totals"`
		Received int `json:"received"`
	} `json:"groups"`
	Thresholds struct {
		BounceRate    float64 `json:"bounce_rate"`
		ComplaintRate float64 `json:"complaint_rate"`
	} `json:"thresholds"`
	Buckets []struct {
		Start      time.Time `json:"start"`
		Sent       int       `json:"sent"`
		Delivered  int       `json:"delivered"`
		Bounced    int       `json:"bounced"`
		Complained int       `json:"complained"`
		Failed     int       `json:"failed"`
		Suppressed int       `json:"suppressed"`
		Opened     int       `json:"opened"`
		Clicked    int       `json:"clicked"`
	} `json:"buckets"`
}

func getStats(t *testing.T, h http.Handler, path, key string) (int, statsTestResponse) {
	t.Helper()
	rec := jsonRequest(t, h, "GET", path, key, nil, nil)
	var body statsTestResponse
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("stats json: %v", err)
		}
	}
	return rec.Code, body
}

func TestStatsCountsHumanOpensAndClicks(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	p, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	record := func(typ, subjectID string, data map[string]any) {
		t.Helper()
		if _, err := d.Store.RecordEvent(ctx, p.ID, typ, "email", subjectID, data); err != nil {
			t.Fatal(err)
		}
	}
	record("email.opened", "em_1", map[string]any{"bot": false})
	record("email.opened", "em_1", map[string]any{"bot": true})
	record("email.clicked", "em_1", map[string]any{"bot": false, "url": "https://example.com"})
	record("email.clicked", "em_1", map[string]any{"bot": true, "url": "https://example.com"})
	// Events without a metadata flag count as human (metadata tracking off).
	record("email.opened", "em_2", map[string]any{})
	code, body := getStats(t, r, "/v1/stats?range=24h", key)
	if code != http.StatusOK {
		t.Fatalf("stats status=%d", code)
	}
	if body.Totals.Opened != 2 || body.Totals.Clicked != 1 {
		t.Fatalf("totals opened=%d clicked=%d, want 2/1", body.Totals.Opened, body.Totals.Clicked)
	}
	var opened, clicked int
	for _, b := range body.Buckets {
		opened += b.Opened
		clicked += b.Clicked
	}
	if opened != 2 || clicked != 1 {
		t.Fatalf("bucket sums opened=%d clicked=%d, want 2/1", opened, clicked)
	}
}

func TestStatsEndpointAggregatesProjectEvents(t *testing.T) {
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
	r := New(d)
	record := func(projectID, typ, subjectType, subjectID string) string {
		t.Helper()
		e, err := d.Store.RecordEvent(ctx, projectID, typ, subjectType, subjectID, nil)
		if err != nil {
			t.Fatal(err)
		}
		return e.ID
	}

	record(p.ID, "email.sent", "email", "em_one")
	record(p.ID, "email.delivered", "email", "em_one")
	record(p.ID, "email.bounced", "email", "em_one")
	record(p.ID, "email.complained", "email", "em_one")
	record(p.ID, "email.failed", "email", "em_three")
	record(p.ID, "email.suppressed", "email", "em_two")
	record(p.ID, "email.suppressed", "email", "em_two")
	record(p.ID, "inbound.received", "inbound", "in_one")
	oldSent := record(p.ID, "email.sent", "email", "em_old")
	recentSent := record(p.ID, "email.sent", "email", "em_recent")
	record(other.ID, "email.sent", "email", "em_other")
	if _, err := d.DB.Exec(ctx, `UPDATE events SET created_at = now() - interval '25 hours' WHERE id = $1`, oldSent); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(ctx, `UPDATE events SET created_at = now() - interval '2 hours' WHERE id = $1`, recentSent); err != nil {
		t.Fatal(err)
	}

	code, body := getStats(t, r, "/v1/stats?range=24h", key)
	if code != http.StatusOK {
		t.Fatalf("stats status=%d", code)
	}
	if body.Range != "24h" || len(body.Buckets) != 24 {
		t.Fatalf("range=%q buckets=%d, want 24h/24", body.Range, len(body.Buckets))
	}
	if body.Totals.Sent != 2 || body.Totals.Delivered != 1 || body.Totals.Bounced != 1 || body.Totals.Complained != 1 || body.Totals.Failed != 1 || body.Totals.Suppressed != 1 || body.Received != 1 {
		t.Fatalf("totals %+v received=%d, want sent=2 delivered=1 bounced=1 complained=1 failed=1 suppressed=1 received=1", body.Totals, body.Received)
	}
	if body.Thresholds.BounceRate != 0.02 || body.Thresholds.ComplaintRate != 0.001 {
		t.Fatalf("thresholds %+v", body.Thresholds)
	}
	var sums struct{ sent, delivered, bounced, complained, failed, suppressed int }
	for i, bucket := range body.Buckets {
		if i > 0 && !bucket.Start.After(body.Buckets[i-1].Start) {
			t.Fatalf("bucket %d start %s is not ordered", i, bucket.Start)
		}
		if bucket.Start.Location() != time.UTC {
			t.Fatalf("bucket start location %s, want UTC", bucket.Start.Location())
		}
		sums.sent += bucket.Sent
		sums.delivered += bucket.Delivered
		sums.bounced += bucket.Bounced
		sums.complained += bucket.Complained
		sums.failed += bucket.Failed
		sums.suppressed += bucket.Suppressed
	}
	if sums.sent != body.Totals.Sent || sums.delivered != body.Totals.Delivered || sums.bounced != body.Totals.Bounced || sums.complained != body.Totals.Complained || sums.failed != body.Totals.Failed || sums.suppressed != body.Totals.Suppressed {
		t.Fatalf("bucket sums %+v do not match totals %+v", sums, body.Totals)
	}

	code, week := getStats(t, r, "/v1/stats?range=7d", key)
	if code != http.StatusOK || week.Range != "7d" || len(week.Buckets) != 7 {
		t.Fatalf("7d stats status=%d range=%q buckets=%d", code, week.Range, len(week.Buckets))
	}
	code, _ = getStats(t, r, "/v1/stats?range=1h", key)
	if code != http.StatusBadRequest {
		t.Fatalf("invalid range status=%d, want 400", code)
	}
	code, cross := getStats(t, r, "/v1/stats?range=24h", otherKey)
	if code != http.StatusOK || cross.Totals.Sent != 1 || cross.Received != 0 {
		t.Fatalf("other project stats status=%d totals=%+v received=%d, want one sent only", code, cross.Totals, cross.Received)
	}
}

func TestStatsDomainAndTagFilters(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	p, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	makeEmail := func(sender string, tags map[string]string) string {
		t.Helper()
		e, _, err := d.Store.CreateEmail(ctx, store.CreateEmailInput{
			ProjectID: p.ID, Sender: sender, Subject: "Hi", Tags: tags,
			To: []string{"jordan@example.com"},
		})
		if err != nil {
			t.Fatal(err)
		}
		return e.ID
	}
	record := func(typ, subjectType, subjectID string) {
		t.Helper()
		if _, err := d.Store.RecordEvent(ctx, p.ID, typ, subjectType, subjectID, nil); err != nil {
			t.Fatal(err)
		}
	}
	receipt := makeEmail("Acme Billing <billing@mail.acme.test>", map[string]string{"kind": "receipt"})
	record("email.sent", "email", receipt)
	record("email.delivered", "email", receipt)
	other := makeEmail("ops@other.example", map[string]string{"kind": "receipt"})
	record("email.sent", "email", other)
	record("email.bounced", "email", other)
	auth := makeEmail("Acme <billing@mail.acme.test>", map[string]string{"kind": "auth"})
	record("email.sent", "email", auth)
	record("email.suppressed", "email", auth)

	makeInbound := func(id, mailFrom string) {
		t.Helper()
		sum := sha256.Sum256([]byte(id))
		raw := []byte("raw-" + id)
		if _, err := d.DB.Exec(ctx, `
			INSERT INTO inbound_messages (id, project_id, status, source, envelope_recipients, mail_from, subject, size_bytes, sha256, raw)
			VALUES ($1, $2, 'parsed', 'push', ARRAY['billing@in.acme.test'], $3, 'Re: Hi', $4, $5, $6)`,
			id, p.ID, mailFrom, len(raw), sum[:], raw); err != nil {
			t.Fatal(err)
		}
		record("inbound.received", "inbound", id)
	}
	makeInbound("in_domain_a", "morgan@mail.acme.test")
	makeInbound("in_domain_b", "riley@other.example")

	type want struct {
		sent, delivered, bounced, suppressed, received int
	}
	check := func(path string, w want) {
		t.Helper()
		code, body := getStats(t, r, path, key)
		if code != http.StatusOK {
			t.Fatalf("%s status=%d, want 200", path, code)
		}
		got := want{body.Totals.Sent, body.Totals.Delivered, body.Totals.Bounced, body.Totals.Suppressed, body.Received}
		if got != w {
			t.Fatalf("%s totals=%+v received=%d, want %+v", path, body.Totals, body.Received, w)
		}
	}
	check("/v1/stats?range=24h", want{sent: 3, delivered: 1, bounced: 1, suppressed: 1, received: 2})
	check("/v1/stats?range=24h&domain=MAIL.ACME.TEST", want{sent: 2, delivered: 1, suppressed: 1, received: 1})
	check("/v1/stats?range=24h&domain=other.example", want{sent: 1, bounced: 1, received: 1})
	check("/v1/stats?range=24h&domain=absent.example", want{})
	check("/v1/stats?range=24h&tag=kind=receipt", want{sent: 2, delivered: 1, bounced: 1})
	check("/v1/stats?range=24h&domain=mail.acme.test&tag=kind=receipt", want{sent: 1, delivered: 1})
	check("/v1/stats?range=24h&tag=kind=auth", want{sent: 1, suppressed: 1})

	for _, path := range []string{
		"/v1/stats?range=24h&domain=",
		"/v1/stats?range=24h&domain=bad%20domain.example",
		"/v1/stats?range=24h&domain=other%40example.com",
		"/v1/stats?range=24h&tag=kind",
		"/v1/stats?range=24h&tag==receipt",
		"/v1/stats?range=24h&tag=kind=",
	} {
		if code, _ := getStats(t, r, path, key); code != http.StatusBadRequest {
			t.Fatalf("%s status=%d, want 400", path, code)
		}
	}
}

func TestStatsGroupBy(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	p, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	makeEmail := func(sender string, tags map[string]string) string {
		t.Helper()
		e, _, err := d.Store.CreateEmail(ctx, store.CreateEmailInput{
			ProjectID: p.ID, Sender: sender, Subject: "Hi", Tags: tags,
			To: []string{"jordan@example.com"},
		})
		if err != nil {
			t.Fatal(err)
		}
		return e.ID
	}
	record := func(typ, subjectType, subjectID string) {
		t.Helper()
		if _, err := d.Store.RecordEvent(ctx, p.ID, typ, subjectType, subjectID, nil); err != nil {
			t.Fatal(err)
		}
	}
	receipt := makeEmail("Acme Billing <billing@mail.acme.test>", map[string]string{"kind": "receipt"})
	record("email.sent", "email", receipt)
	record("email.delivered", "email", receipt)
	other := makeEmail("ops@other.example", map[string]string{"kind": "receipt"})
	record("email.sent", "email", other)
	record("email.bounced", "email", other)
	auth := makeEmail("Acme <billing@mail.acme.test>", map[string]string{"kind": "auth"})
	record("email.sent", "email", auth)
	record("email.suppressed", "email", auth)
	multi := makeEmail("multi@other.example", map[string]string{"kind": "receipt", "region": "eu"})
	record("email.sent", "email", multi)
	plain := makeEmail("Local Sender", nil)
	record("email.sent", "email", plain)
	// Only handoff outcomes set emails.provider; auth (suppressed) and plain
	// stay null and must land in no provider group.
	for id, provider := range map[string]string{receipt: "ses", other: "smtp", multi: "smtp"} {
		if _, err := d.DB.Exec(ctx, `UPDATE emails SET provider = $2 WHERE id = $1`, id, provider); err != nil {
			t.Fatal(err)
		}
	}

	makeInbound := func(id, mailFrom string) {
		t.Helper()
		sum := sha256.Sum256([]byte(id))
		raw := []byte("raw-" + id)
		if _, err := d.DB.Exec(ctx, `
			INSERT INTO inbound_messages (id, project_id, status, source, envelope_recipients, mail_from, subject, size_bytes, sha256, raw)
			VALUES ($1, $2, 'parsed', 'push', ARRAY['billing@in.acme.test'], $3, 'Re: Hi', $4, $5, $6)`,
			id, p.ID, mailFrom, len(raw), sum[:], raw); err != nil {
			t.Fatal(err)
		}
		record("inbound.received", "inbound", id)
	}
	makeInbound("in_group_a", "morgan@mail.acme.test")
	makeInbound("in_group_b", "riley@other.example")
	makeInbound("in_group_c", "")

	type wantGroup struct {
		key                            string
		sent, delivered, bounced       int
		complained, failed, suppressed int
		received                       int
	}
	checkGroups := func(path string, want []wantGroup) {
		t.Helper()
		code, body := getStats(t, r, path, key)
		if code != http.StatusOK {
			t.Fatalf("%s status=%d, want 200", path, code)
		}
		if body.Groups == nil {
			t.Fatalf("%s groups absent, want present", path)
		}
		if len(body.Groups) != len(want) {
			t.Fatalf("%s groups=%+v, want %d groups %+v", path, body.Groups, len(want), want)
		}
		for i, w := range want {
			g := body.Groups[i]
			got := wantGroup{g.Key, g.Totals.Sent, g.Totals.Delivered, g.Totals.Bounced, g.Totals.Complained, g.Totals.Failed, g.Totals.Suppressed, g.Received}
			if got != w {
				t.Fatalf("%s group %d=%+v, want %+v", path, i, got, w)
			}
		}
	}
	// Totals count every subject: 5 sent (incl. the domain-less sender), 3 received.
	code, body := getStats(t, r, "/v1/stats?range=24h&group_by=domain", key)
	if code != http.StatusOK || body.Totals.Sent != 5 || body.Received != 3 || len(body.Buckets) != 24 {
		t.Fatalf("grouped totals status=%d totals=%+v received=%d buckets=%d", code, body.Totals, body.Received, len(body.Buckets))
	}
	checkGroups("/v1/stats?range=24h&group_by=domain", []wantGroup{
		{key: "mail.acme.test", sent: 2, delivered: 1, suppressed: 1, received: 1},
		{key: "other.example", sent: 2, bounced: 1, received: 1},
	})
	checkGroups("/v1/stats?range=24h&group_by=domain&domain=mail.acme.test", []wantGroup{
		{key: "mail.acme.test", sent: 2, delivered: 1, suppressed: 1, received: 1},
	})
	checkGroups("/v1/stats?range=24h&group_by=tag", []wantGroup{
		{key: "kind=auth", sent: 1, suppressed: 1},
		{key: "kind=receipt", sent: 3, delivered: 1, bounced: 1},
		{key: "region=eu", sent: 1},
	})
	// The multi-tag email matches the filter and still counts in each of its
	// own tag groups, so region=eu appears alongside kind=receipt.
	checkGroups("/v1/stats?range=24h&group_by=tag&tag=kind=receipt", []wantGroup{
		{key: "kind=receipt", sent: 3, delivered: 1, bounced: 1},
		{key: "region=eu", sent: 1},
	})
	checkGroups("/v1/stats?range=24h&group_by=domain&tag=kind=receipt", []wantGroup{
		{key: "mail.acme.test", sent: 1, delivered: 1},
		{key: "other.example", sent: 2, bounced: 1},
	})
	checkGroups("/v1/stats?range=24h&group_by=domain&domain=absent.example", []wantGroup{})
	checkGroups("/v1/stats?range=24h&group_by=provider", []wantGroup{
		{key: "ses", sent: 1, delivered: 1},
		{key: "smtp", sent: 2, bounced: 1},
	})
	checkGroups("/v1/stats?range=24h&group_by=provider&tag=kind=receipt", []wantGroup{
		{key: "ses", sent: 1, delivered: 1},
		{key: "smtp", sent: 2, bounced: 1},
	})
	checkGroups("/v1/stats?range=24h&group_by=provider&domain=mail.acme.test", []wantGroup{
		{key: "ses", sent: 1, delivered: 1},
	})
	for id, cols := range map[string][]string{receipt: {"welcome", "news"}, other: {"welcome", "news"}, auth: {"", "digest"}} {
		if _, err := d.DB.Exec(ctx, `UPDATE emails SET template_id = NULLIF($2,''), topic_id = NULLIF($3,'') WHERE id = $1`, id, cols[0], cols[1]); err != nil {
			t.Fatal(err)
		}
	}
	checkGroups("/v1/stats?range=24h&group_by=template", []wantGroup{
		{key: "welcome", sent: 2, delivered: 1, bounced: 1},
	})
	checkGroups("/v1/stats?range=24h&group_by=topic", []wantGroup{
		{key: "digest", sent: 1, suppressed: 1},
		{key: "news", sent: 2, delivered: 1, bounced: 1},
	})
	checkGroups("/v1/stats?range=24h&group_by=topic&tag=kind=receipt", []wantGroup{
		{key: "news", sent: 2, delivered: 1, bounced: 1},
	})

	_, ungrouped := getStats(t, r, "/v1/stats?range=24h", key)
	if ungrouped.Groups != nil {
		t.Fatalf("ungrouped stats groups=%+v, want absent", ungrouped.Groups)
	}
	for _, path := range []string{
		"/v1/stats?range=24h&group_by=",
		"/v1/stats?range=24h&group_by=week",
		"/v1/stats?range=24h&group_by=DOMAIN",
	} {
		if code, _ := getStats(t, r, path, key); code != http.StatusBadRequest {
			t.Fatalf("%s status=%d, want 400", path, code)
		}
	}
}
