package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestDirectWarmupSchedulesCRUD(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	today := time.Now().UTC().Format(time.DateOnly)

	rec := jsonRequest(t, r, "POST", "/v1/direct-warmup-schedules", key, map[string]any{
		"scope": "domain", "target": "Example.COM", "start_date": today,
		"initial_cap": 2, "daily_increment": 3, "max_cap": 20,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create schedule: %d %s", rec.Code, rec.Body)
	}
	created := mustJSON[struct {
		ID             string `json:"id"`
		Scope          string `json:"scope"`
		Target         string `json:"target"`
		StartDate      string `json:"start_date"`
		InitialCap     int    `json:"initial_cap"`
		DailyIncrement int    `json:"daily_increment"`
		MaxCap         int    `json:"max_cap"`
		Enabled        bool   `json:"enabled"`
		TodayUsed      int    `json:"today_used"`
		TodayCap       int    `json:"today_cap"`
	}](t, rec.Body.Bytes())
	if created.ID == "" || created.Scope != "domain" || created.Target != "example.com" || created.StartDate != today ||
		created.InitialCap != 2 || created.DailyIncrement != 3 || created.MaxCap != 20 || !created.Enabled || created.TodayUsed != 0 || created.TodayCap != 2 {
		t.Fatalf("created schedule %+v", created)
	}
	rec = jsonRequest(t, r, "POST", "/v1/direct-warmup-schedules", key, map[string]any{"scope": "domain", "target": "example.com"}, nil)
	if rec.Code != http.StatusConflict || !contains(rec.Body.String(), "warmup_schedule_exists") {
		t.Fatalf("duplicate schedule: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/direct-warmup-schedules", key, map[string]any{"scope": "ip", "target": "203.0.113.9", "initial_cap": 1, "max_cap": 5, "daily_increment": 1}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create ip schedule: %d %s", rec.Code, rec.Body)
	}
	ipID := mustJSON[struct {
		ID string `json:"id"`
	}](t, rec.Body.Bytes()).ID
	rec = jsonRequest(t, r, "GET", "/v1/direct-warmup-schedules", key, nil, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), created.ID) || !contains(rec.Body.String(), ipID) {
		t.Fatalf("list schedules: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/direct-warmup-schedules/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), `"target":"example.com"`) {
		t.Fatalf("get schedule: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/direct-warmup-schedules/"+created.ID, key, map[string]any{"enabled": false, "max_cap": 30}, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), `"enabled":false`) || !contains(rec.Body.String(), `"max_cap":30`) || !contains(rec.Body.String(), `"initial_cap":2`) {
		t.Fatalf("patch schedule: %d %s", rec.Code, rec.Body)
	}
	for _, body := range []map[string]any{
		{"scope": "domain", "target": ""},
		{"scope": "ip", "target": "not-an-ip"},
		{"scope": "domain", "target": "bad domain"},
		{"scope": "ip", "target": "203.0.113.10", "start_date": "not-a-date"},
		{"scope": "ip", "target": "203.0.113.10", "initial_cap": -1},
		{"scope": "ip", "target": "203.0.113.10", "max_cap": 1, "initial_cap": 5},
	} {
		rec = jsonRequest(t, r, "POST", "/v1/direct-warmup-schedules", key, body, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid schedule %v: %d %s", body, rec.Code, rec.Body)
		}
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/direct-warmup-schedules/"+created.ID, key, map[string]any{"max_cap": 1}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("patch max below initial: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "DELETE", "/v1/direct-warmup-schedules/"+ipID, key, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete schedule: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/direct-warmup-schedules/"+ipID, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted schedule: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "DELETE", "/v1/direct-warmup-schedules/"+ipID, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete gone schedule: %d %s", rec.Code, rec.Body)
	}
}
