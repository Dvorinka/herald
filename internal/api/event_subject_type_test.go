package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestEventsCarrySubjectTypeAndTypeFilter(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	d := deps(pool)
	key := projectAndKey(t, d)
	r := New(d)
	var projectID string
	if err := pool.QueryRow(ctx, `SELECT id FROM projects LIMIT 1`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	for _, ev := range []struct{ id, typ, subjType, subjID string }{
		{"ev_subj01", "email.sent", "email", "em_subj01"},
		{"ev_subj02", "email.bounced", "email", "em_subj01"},
		{"ev_subj03", "inbound.stored", "inbound", "in_subj01"},
	} {
		if _, err := pool.Exec(ctx, `INSERT INTO events (id, project_id, type, subject_type, subject_id, data) VALUES ($1,$2,$3,$4,$5,'{}')`, ev.id, projectID, ev.typ, ev.subjType, ev.subjID); err != nil {
			t.Fatal(err)
		}
	}
	type evRow struct {
		ID          string `json:"id"`
		Type        string `json:"type"`
		SubjectType string `json:"subject_type"`
		SubjectID   string `json:"subject_id"`
	}
	list := func(path string) ([]evRow, int) {
		rec := jsonRequest(t, r, "GET", path, key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
		}
		var out struct {
			Data []evRow `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Data, rec.Code
	}
	rows, _ := list("/v1/events?limit=100")
	byID := map[string]evRow{}
	for _, row := range rows {
		byID[row.ID] = row
	}
	if got := byID["ev_subj01"]; got.SubjectType != "email" || got.SubjectID != "em_subj01" {
		t.Errorf("email event = %+v, want subject_type email", got)
	}
	if got := byID["ev_subj03"]; got.SubjectType != "inbound" {
		t.Errorf("inbound event = %+v, want subject_type inbound", got)
	}
	filtered, _ := list("/v1/events?type=email.bounced")
	if len(filtered) != 1 || filtered[0].ID != "ev_subj02" {
		t.Errorf("type filter = %+v, want only ev_subj02", filtered)
	}
	prefixed, _ := list("/v1/events?type=email.*")
	if len(prefixed) != 2 {
		t.Errorf("type prefix filter = %+v, want both email events", prefixed)
	}
	rec := jsonRequest(t, r, "GET", "/v1/events?type=email.unknown", key, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown type: %d %s, want 400", rec.Code, rec.Body)
	}
	var errBody struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &errBody)
	if errBody.Error.Code != "invalid_filter" {
		t.Errorf("unknown type code = %q, want invalid_filter", errBody.Error.Code)
	}
}
