package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestAlertThresholdsDefaultsAndPatch(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	p, _, adminKey, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, _, sendKey, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Send})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	got, err := d.Store.GetAlertThresholds(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.BounceRate != 0.02 || got.ComplaintRate != 0.001 {
		t.Fatalf("defaults: %+v, want {0.02 0.001}", got)
	}

	rec := jsonRequest(t, r, "GET", "/v1/settings/alert-thresholds", adminKey, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET thresholds: %d %s", rec.Code, rec.Body)
	}
	var body store.AlertThresholds
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body != got {
		t.Fatalf("GET body %+v, want %+v", body, got)
	}

	rec = jsonRequest(t, r, "PATCH", "/v1/settings/alert-thresholds", adminKey, map[string]any{"bounce_rate": 0.05}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH thresholds: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.BounceRate != 0.05 || body.ComplaintRate != 0.001 {
		t.Fatalf("after patch: %+v, want bounce 0.05 complaint 0.001", body)
	}

	_, stats := getStats(t, r, "/v1/stats", adminKey)
	if stats.Thresholds.BounceRate != 0.05 || stats.Thresholds.ComplaintRate != 0.001 {
		t.Fatalf("stats thresholds %+v, want {0.05 0.001}", stats.Thresholds)
	}

	for _, payload := range []map[string]any{
		{"bounce_rate": 0.0},
		{"complaint_rate": 1.5},
		{"bounce_rate": -0.1},
		{},
	} {
		rec = jsonRequest(t, r, "PATCH", "/v1/settings/alert-thresholds", adminKey, payload, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("PATCH %v: %d %s, want 400", payload, rec.Code, rec.Body)
		}
	}

	rec = jsonRequest(t, r, "GET", "/v1/settings/alert-thresholds", sendKey, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("send key GET: %d %s, want 403", rec.Code, rec.Body)
	}
	other, _, _, err := d.Store.CreateProject(ctx, "initech", "Initech", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if og, _ := d.Store.GetAlertThresholds(ctx, other.ID); og.BounceRate != 0.02 {
		t.Fatalf("other project bounce %v, want default 0.02", og.BounceRate)
	}
}
