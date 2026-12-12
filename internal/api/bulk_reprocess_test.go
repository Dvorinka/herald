package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestBulkReprocessInboundStatusFilterAndRawExpiredSkip(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	d := deps(pool)
	key := projectAndKey(t, d)
	var projectID string
	if err := pool.QueryRow(ctx, `SELECT id FROM projects LIMIT 1`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	r := New(d)

	accept := func(text string) string {
		raw := []byte("From: a@example.com\r\nTo: b@example.com\r\nSubject: hi\r\n\r\n" + text + "\r\n")
		sha := sha256.Sum256(raw)
		stored, _, err := d.Store.StoreInboundRaw(ctx, projectID, "push", []string{"b@example.com"}, raw, sha[:], sha[:], nil, "", "")
		if err != nil {
			t.Fatal(err)
		}
		return stored.ID
	}
	failedID := accept("bad one")
	okID := accept("good one")
	sweptID := accept("swept one")
	if _, err := pool.Exec(ctx, `UPDATE inbound_messages SET status='failed', raw = NULL WHERE id=$1`, failedID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE inbound_messages SET status='failed' WHERE id=$1`, okID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE inbound_messages SET status='received', raw = NULL WHERE id=$1`, sweptID); err != nil {
		t.Fatal(err)
	}

	// Status filter narrows to the two failed messages; the swept-raw one
	// is counted skipped, the parseable one reprocessed.
	rec := jsonRequest(t, r, "POST", "/v1/inbound/reprocess", key, map[string]any{"status": "failed"}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("bulk reprocess: %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Reprocessed []struct {
			ID string `json:"id"`
		} `json:"reprocessed"`
		SkippedRawExpired int     `json:"skipped_raw_expired"`
		Failed            int     `json:"failed"`
		NextAfter         *string `json:"next_after"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	// failedID has no raw either, so both failed rows are skipped here;
	// okID was set failed but keeps its raw, so exactly it reprocesses.
	if len(out.Reprocessed) != 1 || out.Reprocessed[0].ID != okID {
		t.Fatalf("reprocessed = %+v, want only %s", out.Reprocessed, okID)
	}
	if out.SkippedRawExpired != 1 || out.Failed != 0 {
		t.Fatalf("skipped=%d failed=%d, want 1/0", out.SkippedRawExpired, out.Failed)
	}
	if out.NextAfter != nil {
		t.Fatalf("next_after = %q, want null at end of sweep", *out.NextAfter)
	}

	// A limited sweep resumes past its last examined row instead of
	// reprocessing the same oldest rows on every call: okID reprocessed
	// above is now 'parsed', so a fresh failed sweep at limit=1 examines
	// only the swept failedID and reports it as next_after.
	laterID := accept("later failed")
	if _, err := pool.Exec(ctx, `UPDATE inbound_messages SET status='failed' WHERE id=$1`, laterID); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "POST", "/v1/inbound/reprocess", key, map[string]any{"status": "failed", "limit": 1}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("bulk reprocess page 1: %d %s", rec.Code, rec.Body)
	}
	var page1 struct {
		NextAfter *string `json:"next_after"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page1); err != nil {
		t.Fatal(err)
	}
	if page1.NextAfter == nil || *page1.NextAfter != failedID {
		t.Fatalf("page1 next_after = %v, want %s", page1.NextAfter, failedID)
	}
	rec = jsonRequest(t, r, "POST", "/v1/inbound/reprocess", key, map[string]any{"status": "failed", "limit": 1, "after": failedID}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("bulk reprocess page 2: %d %s", rec.Code, rec.Body)
	}
	var page2 struct {
		NextAfter *string `json:"next_after"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page2); err != nil {
		t.Fatal(err)
	}
	if page2.NextAfter != nil {
		t.Fatalf("page2 next_after = %q, want null", *page2.NextAfter)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/inbound/reprocess", key, map[string]any{"after": "in_unknown"}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad after: %d %s", rec.Code, rec.Body)
	}

	// Invalid status and limit are rejected.
	if rec := jsonRequest(t, r, "POST", "/v1/inbound/reprocess", key, map[string]any{"status": "bogus"}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad status: %d %s", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/inbound/reprocess", key, map[string]any{"limit": 101}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad limit: %d %s", rec.Code, rec.Body)
	}
}
