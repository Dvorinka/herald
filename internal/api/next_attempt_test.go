package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestDetailReadsCarryStoredScheduleFacts(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	d := deps(pool)
	key := projectAndKey(t, d)
	var projectID string
	if err := pool.QueryRow(ctx, `SELECT id FROM projects LIMIT 1`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	r := New(d)
	rec := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "Billing <billing@example.com>", "to": []string{"to@example.com"},
		"subject": "Next attempt", "html": "<p>hi</p>",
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
			NextAttemptAt time.Time `json:"next_attempt_at"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.NextAttemptAt
	}
	if getEmail().IsZero() {
		t.Fatal("next_attempt_at zero before UPDATE")
	}
	want := time.Date(2026, 12, 12, 10, 30, 0, 0, time.UTC)
	if _, err := pool.Exec(ctx, `UPDATE emails SET next_attempt_at=$2 WHERE id=$1`, sent.ID, want); err != nil {
		t.Fatal(err)
	}
	if got := getEmail(); !got.Equal(want) {
		t.Errorf("next_attempt_at=%v want %v", got, want)
	}

	// Inbound: push raw, processed_at set first by processing path; assert field present after UPDATE.
	raw := []byte("From: a@example.com\r\nTo: b@example.com\r\nSubject: hi\r\n\r\nbody\r\n")
	sha := sha256.Sum256(raw)
	m, _, err := d.Store.StoreInboundRaw(ctx, projectID, "rest", []string{"b@example.com"}, raw, sha[:], sha[:], nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	getIn := func() *time.Time {
		rec := jsonRequest(t, r, "GET", "/v1/inbound/"+m.ID, key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("get inbound: %d %s", rec.Code, rec.Body)
		}
		var out struct {
			ProcessedAt *time.Time `json:"processed_at"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.ProcessedAt
	}
	if got := getIn(); got != nil {
		t.Errorf("processed_at=%v want null before processing", got)
	}
	if _, err := pool.Exec(ctx, `UPDATE inbound_messages SET processed_at=$2 WHERE id=$1`, m.ID, want); err != nil {
		t.Fatal(err)
	}
	if got := getIn(); got == nil || !got.Equal(want) {
		t.Errorf("processed_at=%v want %v", got, want)
	}
}
