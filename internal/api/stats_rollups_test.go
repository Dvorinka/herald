package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestStatsRollupsEndpoint(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	p, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	if _, err := d.Store.RecordEvent(ctx, p.ID, "email.sent", "email", "em_roll1", nil); err != nil {
		t.Fatal(err)
	}
	if err := d.Store.RefreshEventRollups(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	rec := jsonRequest(t, r, "GET", "/v1/stats/rollups", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	var body struct {
		Days []struct {
			Day  string `json:"day"`
			Sent int    `json:"sent"`
		} `json:"days"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Days) != 1 || body.Days[0].Sent != 1 || body.Days[0].Day != time.Now().UTC().Format("2006-01-02") {
		t.Fatalf("days = %+v, want today sent=1", body.Days)
	}
	for _, path := range []string{
		"/v1/stats/rollups?from=2026-01-02&to=2026-01-01",
		"/v1/stats/rollups?from=not-a-date",
		"/v1/stats/rollups?from=2020-01-01&to=2026-01-01",
	} {
		if rec := jsonRequest(t, r, "GET", path, key, nil, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400 (%s)", path, rec.Code, rec.Body)
		}
	}
	if rec := jsonRequest(t, r, "GET", "/v1/stats/rollups", "hk_invalid", nil, nil); rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), `"sent":1`) {
		t.Fatalf("unauthenticated status = %d, want rejection", rec.Code)
	}
}
