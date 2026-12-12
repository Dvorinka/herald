package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestGetEventByID(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	d := deps(pool)
	key := projectAndKey(t, d)
	r := New(d)
	var projectID string
	if err := pool.QueryRow(ctx, `SELECT id FROM projects LIMIT 1`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO events (id, project_id, type, subject_type, subject_id, data) VALUES ('ev_detail1', $1, 'email.bounced', 'email', 'em_detail1', '{"detail":"Bounced","response":"550 no"}')`, projectID); err != nil {
		t.Fatal(err)
	}
	// A second project must not see the row.
	_, _, otherKey, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}

	rec := jsonRequest(t, r, "GET", "/v1/events/ev_detail1", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("own event: %d %s, want 200", rec.Code, rec.Body)
	}
	var ev struct {
		ID       string  `json:"id"`
		Type     string  `json:"type"`
		Detail   *string `json:"detail"`
		Response *string `json:"response"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ev); err != nil {
		t.Fatal(err)
	}
	if ev.ID != "ev_detail1" || ev.Type != "email.bounced" || ev.Detail == nil || *ev.Detail != "Bounced" || ev.Response == nil || *ev.Response != "550 no" {
		t.Errorf("event = %+v", ev)
	}
	for _, tc := range []struct {
		name, path, token string
		want              int
	}{
		{"foreign", "/v1/events/ev_detail1", otherKey, http.StatusNotFound},
		{"unknown", "/v1/events/ev_missing", key, http.StatusNotFound},
		{"no key", "/v1/events/ev_detail1", "", http.StatusUnauthorized},
	} {
		rec := jsonRequest(t, r, "GET", tc.path, tc.token, nil, nil)
		if rec.Code != tc.want {
			t.Fatalf("%s: %d %s, want %d", tc.name, rec.Code, rec.Body, tc.want)
		}
		if tc.want == http.StatusNotFound {
			var errBody struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &errBody)
			if errBody.Error.Code != "not_found" {
				t.Errorf("%s code = %q, want not_found", tc.name, errBody.Error.Code)
			}
		}
	}
}
