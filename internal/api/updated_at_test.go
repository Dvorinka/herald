package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestDetailReadsCarryStoredUpdatedAt(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	d := deps(pool)
	key := projectAndKey(t, d)
	r := New(d)
	rec := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "Billing <billing@example.com>", "to": []string{"to@example.com"},
		"subject": "Updated at", "html": "<p>hi</p>",
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send: %d %s", rec.Code, rec.Body)
	}
	var sent struct{ ID string }
	_ = json.Unmarshal(rec.Body.Bytes(), &sent)
	getEmail := func() time.Time {
		rec := jsonRequest(t, r, "GET", "/v1/emails/"+sent.ID, key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("get: %d %s", rec.Code, rec.Body)
		}
		var out struct {
			UpdatedAt time.Time `json:"updated_at"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.UpdatedAt
	}
	if getEmail().IsZero() {
		t.Fatal("updated_at zero before UPDATE")
	}
	want := time.Date(2026, 12, 12, 10, 30, 0, 0, time.UTC)
	if _, err := pool.Exec(ctx, `UPDATE emails SET updated_at=$2 WHERE id=$1`, sent.ID, want); err != nil {
		t.Fatal(err)
	}
	if got := getEmail(); !got.Equal(want) {
		t.Errorf("email updated_at=%v want %v", got, want)
	}

	// Webhook delivery: create endpoint, record an event delivery via test
	// is heavy; instead insert a delivery row directly and read the list.
	var projectID string
	if err := pool.QueryRow(ctx, `SELECT id FROM projects LIMIT 1`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	var epID, evID, wdID string
	epID = "we_test01"
	evID = "ev_test01"
	wdID = "wd_test01"
	if _, err := pool.Exec(ctx, `INSERT INTO webhook_endpoints (id, project_id, url, events, secret_encrypted) VALUES ($1,$2,'https://example.com/hook','{"email.*"}','x')`, epID, projectID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO events (id, project_id, type, subject_type, subject_id, data) VALUES ($1,$2,'email.sent','email','em_x','{}')`, evID, projectID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO webhook_deliveries (id, project_id, endpoint_id, event_id, event_type, request_body, updated_at) VALUES ($1,$2,$3,$4,'email.sent','{}',$5)`, wdID, projectID, epID, evID, want); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/webhook-endpoints/"+epID+"/deliveries", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list deliveries: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Data []struct {
			ID        string    `json:"id"`
			UpdatedAt time.Time `json:"updated_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, dd := range list.Data {
		if dd.ID == wdID {
			found = true
			if !dd.UpdatedAt.Equal(want) {
				t.Errorf("delivery updated_at=%v want %v", dd.UpdatedAt, want)
			}
		}
	}
	if !found {
		t.Fatalf("delivery %s not in list: %s", wdID, rec.Body)
	}
}
