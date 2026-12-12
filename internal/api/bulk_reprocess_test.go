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
		stored, _, err := d.Store.StoreInboundRaw(ctx, projectID, "push", []string{"b@example.com"}, raw, sha[:], sha[:], nil)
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
		SkippedRawExpired int `json:"skipped_raw_expired"`
		Failed            int `json:"failed"`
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

	// Invalid status and limit are rejected.
	if rec := jsonRequest(t, r, "POST", "/v1/inbound/reprocess", key, map[string]any{"status": "bogus"}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad status: %d %s", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/inbound/reprocess", key, map[string]any{"limit": 101}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad limit: %d %s", rec.Code, rec.Body)
	}
}
