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

func TestListEmailFromDomainFilters(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	match := sendListedEmail(t, r, key, "jordan.lee@example.com", "From-domain match", nil)
	sendListedEmail(t, r, key, "ops@example.com", "From-domain other", nil)

	ids := func(path string) []string {
		rec := jsonRequest(t, r, "GET", path, key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		var list struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, e := range list.Data {
			out = append(out, e.ID)
		}
		return out
	}
	// sendListedEmail stores the sender as "Billing <billing@example.com>".
	if got := ids("/v1/emails?from=BILLING@EXAMPLE.COM"); len(got) != 2 {
		t.Fatalf("from filter: %v, want both rows", got)
	}
	if got := ids("/v1/emails?from=other@example.com"); len(got) != 0 {
		t.Fatalf("from miss filter: %v, want none", got)
	}
	if got := ids("/v1/emails?domain=EXAMPLE.COM"); len(got) != 2 {
		t.Fatalf("domain filter: %v, want both rows", got)
	}
	if got := ids("/v1/emails?domain=other.example.com"); len(got) != 0 {
		t.Fatalf("domain miss filter: %v, want none", got)
	}
	if got := ids("/v1/emails?from=billing@example.com&domain=example.com"); len(got) != 2 {
		t.Fatalf("from+domain filter: %v, want the match row among both (same sender)", got)
	}
	_ = match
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
		"/v1/emails?from=not-an-address",
		"/v1/emails?domain=not_a_domain",
		"/v1/emails?domain=-bad.com",
		"/v1/inbound?from=not-an-address",
		"/v1/inbound?domain=bad_domain.example",
		"/v1/emails?after=tomorrow",
		"/v1/emails?before=2026-02-30",
	} {
		rec, body := do(t, r, "GET", path, bearer)
		if rec.Code != http.StatusBadRequest || body.Error.Code != "invalid_filter" {
			t.Fatalf("%s: %d %q, want 400 invalid_filter", path, rec.Code, body.Error.Code)
		}
	}
}
