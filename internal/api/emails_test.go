package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/testdb"
)

func sendListedEmail(t *testing.T, h http.Handler, key, to, subject string, tags map[string]string) string {
	t.Helper()
	rec := jsonRequest(t, h, "POST", "/v1/emails", key, map[string]any{
		"from": "Billing <billing@example.com>", "to": []string{to}, "subject": subject, "text": "body", "tags": tags,
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send %s: %d %s", subject, rec.Code, rec.Body)
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.ID == "" {
		t.Fatalf("send %s response %q", subject, rec.Body)
	}
	return out.ID
}

func TestListEmailFilters(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	ctx := context.Background()
	created := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)

	match := sendListedEmail(t, r, key, "jordan.lee@example.com", "Invoice INV-1", map[string]string{"invoice": "INV-1"})
	wrongTag := sendListedEmail(t, r, key, "jordan.lee@example.com", "Invoice INV-2", map[string]string{"invoice": "INV-2"})
	wrongTo := sendListedEmail(t, r, key, "ops@example.com", "Invoice INV-1", map[string]string{"invoice": "INV-1"})
	wrongKey := sendListedEmail(t, r, key, "jordan.lee@example.com", "Kind INV-1", map[string]string{"kind": "INV-1"})
	late := sendListedEmail(t, r, key, "jordan.lee@example.com", "Late invoice INV-1", map[string]string{"invoice": "INV-1"})
	wrongStatus := sendListedEmail(t, r, key, "jordan.lee@example.com", "Wrong-status invoice INV-1", map[string]string{"invoice": "INV-1"})
	for _, id := range []string{match, wrongTag, wrongTo, wrongKey} {
		if _, err := d.DB.Exec(ctx, `UPDATE emails SET created_at = $2, status = 'delivered' WHERE id = $1`, id, created); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.DB.Exec(ctx, `UPDATE emails SET created_at = $2, status = 'delivered' WHERE id = $1`, late, time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(ctx, `UPDATE emails SET created_at = $2 WHERE id = $1`, wrongStatus, created); err != nil {
		t.Fatal(err)
	}

	query := url.Values{
		"status": {"delivered"},
		"tag":    {"invoice=INV-1"},
		"to":     {"JORDAN.LEE@EXAMPLE.COM"},
		"after":  {"2026-12-01"},
		"before": {"2026-12-08"},
	}
	rec := jsonRequest(t, r, "GET", "/v1/emails?"+query.Encode(), key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("filtered list: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Data []struct {
			ID     string            `json:"id"`
			To     []string          `json:"to"`
			Tags   map[string]string `json:"tags"`
			Status string            `json:"status"`
		} `json:"data"`
		NextCursor *string `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 1 || list.Data[0].ID != match || list.Data[0].Tags["invoice"] != "INV-1" || len(list.Data[0].To) != 1 || list.Data[0].To[0] != "jordan.lee@example.com" {
		t.Fatalf("filtered data %+v, want only %s", list.Data, match)
	}

	bounded := url.Values{
		"after":  {"2026-12-02T15:00:00Z"},
		"before": {"2026-12-02T16:00:00Z"},
	}
	rec = jsonRequest(t, r, "GET", "/v1/emails?"+bounded.Encode(), key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("timestamp-bounded list: %d %s", rec.Code, rec.Body)
	}
	var timed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &timed); err != nil {
		t.Fatal(err)
	}
	if len(timed.Data) != 5 {
		t.Fatalf("timestamp-bounded rows %+v, want the five rows created at the inclusive lower bound", timed.Data)
	}
}

func TestListEmailSummaryOverviewFields(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	id := sendListedEmail(t, r, key, "jordan.lee@example.com", "Overview fields", nil)
	if _, err := d.DB.Exec(context.Background(), `UPDATE emails SET status = 'delivered', provider = 'ses', attempts = 2, sent_at = now() WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	rec := jsonRequest(t, r, "GET", "/v1/emails", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list emails: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Data []struct {
			ID       string  `json:"id"`
			Provider *string `json:"provider"`
			Attempts *int    `json:"attempts"`
			SentAt   *string `json:"sent_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 1 || list.Data[0].ID != id || list.Data[0].Provider == nil || *list.Data[0].Provider != "ses" ||
		list.Data[0].Attempts == nil || *list.Data[0].Attempts != 2 || list.Data[0].SentAt == nil {
		t.Fatalf("list summary overview fields %+v", list.Data)
	}
}

func TestListEmailFilterValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	bearer := map[string]string{"Authorization": "Bearer " + key}
	for _, path := range []string{
		"/v1/emails?tag=invoice",
		"/v1/emails?tag=%3DINV-1",
		"/v1/emails?tag=invoice%3D",
		"/v1/emails?to=not-an-address",
		"/v1/emails?after=tomorrow",
		"/v1/emails?before=2026-02-30",
	} {
		rec, body := do(t, r, "GET", path, bearer)
		if rec.Code != http.StatusBadRequest || body.Error.Code != "invalid_filter" {
			t.Fatalf("%s: %d %q, want 400 invalid_filter", path, rec.Code, body.Error.Code)
		}
	}
}
