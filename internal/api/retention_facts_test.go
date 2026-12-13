package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestEmailDetailReportsBodyRetention(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	d := deps(pool)
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "Billing <billing@example.com>", "to": []string{"to@example.com"},
		"subject": "Retention", "html": "<p>hi</p>",
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send: %d %s", rec.Code, rec.Body)
	}
	var sent struct{ ID string }
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil {
		t.Fatalf("send response: %v", err)
	}

	var out struct {
		BodyRetentionDays int     `json:"body_retention_days"`
		BodyPresent       bool    `json:"body_present"`
		HTML              *string `json:"html"`
	}
	get := func() struct {
		BodyRetentionDays int     `json:"body_retention_days"`
		BodyPresent       bool    `json:"body_present"`
		HTML              *string `json:"html"`
	} {
		t.Helper()
		rec := jsonRequest(t, r, "GET", "/v1/emails/"+sent.ID, key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("get: %d %s", rec.Code, rec.Body)
		}
		var got struct {
			BodyRetentionDays int     `json:"body_retention_days"`
			BodyPresent       bool    `json:"body_present"`
			HTML              *string `json:"html"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("get response: %v", err)
		}
		return got
	}

	out = get()
	if out.BodyRetentionDays != 30 || !out.BodyPresent || out.HTML == nil {
		t.Errorf("before sweep: days=%d present=%v html=%v, want 30/true/non-null", out.BodyRetentionDays, out.BodyPresent, out.HTML)
	}

	// A 0-day window sweeps the terminal body; the fact flips with it.
	if _, err := pool.Exec(ctx, `UPDATE emails SET status='sent', created_at = now() - interval '31 days' WHERE id=$1`, sent.ID); err != nil {
		t.Fatal(err)
	}
	// The project id comes from the stored email row.
	var pid string
	if err := pool.QueryRow(ctx, `SELECT project_id FROM emails WHERE id=$1`, sent.ID).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.SetRetention(ctx, pid, store.Retention{InboundDays: 90, OutboundDays: 0}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.SweepRetentionOnce(ctx); err != nil {
		t.Fatal(err)
	}
	out = get()
	if out.BodyRetentionDays != 0 || out.BodyPresent || out.HTML != nil {
		t.Errorf("after sweep: days=%d present=%v html=%v, want 0/false/null", out.BodyRetentionDays, out.BodyPresent, out.HTML)
	}
}

func TestInboundDetailReportsRawRetention(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	d := deps(pool)
	key := projectAndKey(t, d)
	r := New(d)

	raw := []byte("From: Sender <sender@example.com>\r\nTo: rcpt@example.com\r\nSubject: Retention\r\nMessage-ID: <retention-facts@example.com>\r\n\r\nbody\r\n")
	req := httptest.NewRequest("POST", "/v1/inbound", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "message/rfc822")
	req.Header.Set("X-Herald-Rcpt-To", "rcpt@example.com")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("inbound accept: %d %s", rec.Code, rec.Body)
	}
	var accepted struct{ ID string }
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil {
		t.Fatalf("accept response: %v", err)
	}

	get := func() (days int, present bool) {
		t.Helper()
		rec := jsonRequest(t, r, "GET", "/v1/inbound/"+accepted.ID, key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("get: %d %s", rec.Code, rec.Body)
		}
		var out struct {
			RawRetentionDays int  `json:"raw_retention_days"`
			RawPresent       bool `json:"raw_present"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("get response: %v", err)
		}
		return out.RawRetentionDays, out.RawPresent
	}

	if days, present := get(); days != 90 || !present {
		t.Errorf("before sweep: days=%d present=%v, want 90/true", days, present)
	}

	var pid string
	if err := pool.QueryRow(ctx, `SELECT project_id FROM inbound_messages WHERE id=$1`, accepted.ID).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.SetRetention(ctx, pid, store.Retention{InboundDays: 0, OutboundDays: 30}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.SweepRetentionOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if days, present := get(); days != 0 || present {
		t.Errorf("after sweep: days=%d present=%v, want 0/false", days, present)
	}

	rawRec := jsonRequest(t, r, "GET", "/v1/inbound/"+accepted.ID+"/raw", key, nil, nil)
	if rawRec.Code != http.StatusGone {
		t.Errorf("raw after sweep: %d %s, want 410", rawRec.Code, rawRec.Body)
	}
}
