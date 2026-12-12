package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestBulkWebhookReplay(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	ctx := context.Background()
	acme, _, acmeKey, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, _, globexKey, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, readKey, err := d.Store.CreateAPIKey(ctx, acme.ID, "reader", []apikey.Scope{apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	ep, err := d.Store.CreateWebhookEndpoint(ctx, acme.ID, "https://example.com/hook", "Acme hook", []string{"email.*"}, nil, []byte("sealed"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	// Three fanned-out deliveries with known ages and statuses: two failed
	// (3h and 2h old), one delivered (1h old).
	ids := make([]string, 3)
	for i := range ids {
		ev, err := d.Store.RecordEvent(ctx, acme.ID, "email.sent", "email", fmt.Sprintf("em_%d", i), map[string]any{"detail": "x"})
		if err != nil {
			t.Fatal(err)
		}
		ds, _, err := d.Store.ListWebhookDeliveries(ctx, acme.ID, ep.ID, "", 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, del := range ds {
			if del.EventID == ev.ID {
				ids[i] = del.ID
			}
		}
		if ids[i] == "" {
			t.Fatalf("event %s fanned out no delivery", ev.ID)
		}
	}
	set := func(id, status string, created time.Time) {
		if _, err := pool.Exec(ctx, `UPDATE webhook_deliveries SET status = $2, created_at = $3, next_attempt_at = NULL WHERE id = $1`, id, status, created); err != nil {
			t.Fatal(err)
		}
	}
	set(ids[0], "failed", now.Add(-3*time.Hour))
	set(ids[1], "failed", now.Add(-2*time.Hour))
	set(ids[2], "delivered", now.Add(-1*time.Hour))

	path := "/v1/webhook-endpoints/" + ep.ID + "/replay"
	type result struct {
		Matched   int  `json:"matched"`
		Replayed  int  `json:"replayed"`
		Truncated bool `json:"truncated"`
	}
	replay := func(key string, body any) (*result, int) {
		rec := jsonRequest(t, r, "POST", path, key, body, nil)
		var out result
		if rec.Code < 400 {
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode replay result: %v (%s)", err, rec.Body)
			}
		}
		return &out, rec.Code
	}
	statusOf := func(id string) string {
		var s string
		if err := pool.QueryRow(ctx, `SELECT status FROM webhook_deliveries WHERE id = $1`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	// A dry run previews the count and changes nothing.
	out, code := replay(acmeKey, map[string]any{"status": "failed", "dry_run": true})
	if code != http.StatusOK || *out != (result{Matched: 2}) {
		t.Fatalf("dry run failed deliveries: %d %+v, want 200 matched=2 replayed=0", code, *out)
	}
	if statusOf(ids[0]) != "failed" || statusOf(ids[1]) != "failed" {
		t.Fatal("dry run replayed a delivery")
	}
	// The window bound is inclusive below and exclusive above.
	out, _ = replay(acmeKey, map[string]any{"status": "failed", "dry_run": true, "after": now.Add(-3 * time.Hour).Format(time.RFC3339)})
	if out.Matched != 2 {
		t.Fatalf("after inclusive at -3h: matched=%d, want 2", out.Matched)
	}
	out, _ = replay(acmeKey, map[string]any{"status": "failed", "dry_run": true, "after": now.Add(-2 * time.Hour).Add(time.Second).Format(time.RFC3339)})
	if out.Matched != 0 {
		t.Fatalf("after just past -2h: matched=%d, want 0", out.Matched)
	}
	out, _ = replay(acmeKey, map[string]any{"dry_run": true, "before": now.Add(-2 * time.Hour).Format(time.RFC3339)})
	if out.Matched != 1 {
		t.Fatalf("before exclusive at -2h: matched=%d, want 1 (only the -3h delivery)", out.Matched)
	}

	// A real replay resets only the matched deliveries to pending due now.
	out, code = replay(acmeKey, map[string]any{"status": "failed"})
	if code != http.StatusAccepted || *out != (result{Matched: 2, Replayed: 2}) {
		t.Fatalf("replay failed: %d %+v, want 202 matched=2 replayed=2", code, *out)
	}
	if statusOf(ids[0]) != "pending" || statusOf(ids[1]) != "pending" || statusOf(ids[2]) != "delivered" {
		t.Fatalf("after replay: %s %s %s, want pending pending delivered", statusOf(ids[0]), statusOf(ids[1]), statusOf(ids[2]))
	}
	var dueNull bool
	if err := pool.QueryRow(ctx, `SELECT next_attempt_at IS NULL FROM webhook_deliveries WHERE id = $1`, ids[0]).Scan(&dueNull); err != nil || dueNull {
		t.Fatalf("replayed delivery not due now: null=%v err=%v", dueNull, err)
	}

	// No status filter matches every delivery in the window.
	out, _ = replay(acmeKey, map[string]any{})
	if out.Matched != 3 || out.Replayed != 3 {
		t.Fatalf("replay all: %+v, want matched=3 replayed=3", *out)
	}

	// Validation and scope.
	for name, body := range map[string]any{
		"unknown status":  map[string]any{"status": "bogus"},
		"bad after":       map[string]any{"after": "yesterday"},
		"bad before":      map[string]any{"before": "2026-13-40T99:99:99Z"},
		"inverted window": map[string]any{"after": now.Format(time.RFC3339), "before": now.Add(-time.Hour).Format(time.RFC3339)},
	} {
		rec := jsonRequest(t, r, "POST", path, acmeKey, body, nil)
		var eb errorBody
		_ = json.Unmarshal(rec.Body.Bytes(), &eb)
		if rec.Code != http.StatusBadRequest || eb.Error.Code != "invalid_filter" {
			t.Errorf("%s: %d %q, want 400 invalid_filter", name, rec.Code, eb.Error.Code)
		}
	}
	if _, code := replay(readKey, map[string]any{}); code != http.StatusForbidden {
		t.Fatalf("read key bulk replay: %d, want 403", code)
	}
	if _, code := replay(globexKey, map[string]any{}); code != http.StatusNotFound {
		t.Fatalf("foreign endpoint bulk replay: %d, want 404", code)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/webhook-endpoints/we_unknown/replay", acmeKey, map[string]any{}, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown endpoint bulk replay: %d, want 404", rec.Code)
	}
}

func TestBulkWebhookReplayCap(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	ctx := context.Background()
	acme, _, acmeKey, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	ep, err := d.Store.CreateWebhookEndpoint(ctx, acme.ID, "https://example.com/hook", "Acme hook", []string{"email.*"}, nil, []byte("sealed"))
	if err != nil {
		t.Fatal(err)
	}
	ev, err := d.Store.RecordEvent(ctx, acme.ID, "email.sent", "email", "em_cap", map[string]any{"detail": "x"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for i := 0; i < 105; i++ {
		// Staggered one minute apart, oldest first, so the cap drains in order.
		if _, err := pool.Exec(ctx, `INSERT INTO webhook_deliveries (id, project_id, endpoint_id, event_id, event_type, status, request_body, created_at)
			VALUES ($1, $2, $3, $4, 'email.sent', 'failed', '{}', $5)`,
			fmt.Sprintf("wd_cap%03d", i), acme.ID, ep.ID, ev.ID, now.Add(time.Duration(i-105)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	path := "/v1/webhook-endpoints/" + ep.ID + "/replay"
	var out struct {
		Matched   int  `json:"matched"`
		Replayed  int  `json:"replayed"`
		Truncated bool `json:"truncated"`
	}
	rec := jsonRequest(t, r, "POST", path, acmeKey, map[string]any{"status": "failed"}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("first capped replay: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	// The fanned-out delivery is pending, so the 105 failed rows are the match:
	// 100 replayed, truncated, and the five newest stay failed.
	if out.Matched != 105 || out.Replayed != 100 || !out.Truncated {
		t.Fatalf("first capped replay: %+v, want matched=105 replayed=100 truncated", out)
	}
	var failedLeft int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM webhook_deliveries WHERE endpoint_id = $1 AND status = 'failed'`, ep.ID).Scan(&failedLeft); err != nil {
		t.Fatal(err)
	}
	if failedLeft != 5 {
		t.Fatalf("failed after first replay: %d, want 5", failedLeft)
	}
	rec = jsonRequest(t, r, "POST", path, acmeKey, map[string]any{"status": "failed"}, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Matched != 5 || out.Replayed != 5 || out.Truncated {
		t.Fatalf("draining replay: %+v, want matched=5 replayed=5 not truncated", out)
	}
}
