package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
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
	} `json:"totals"`
	Received   int `json:"received"`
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
