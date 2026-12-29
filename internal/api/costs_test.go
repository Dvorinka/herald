package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

type costsResponse struct {
	Range string `json:"range"`
	Email struct {
		Messages  int `json:"messages"`
		Delivered int `json:"delivered"`
		Groups    []struct {
			Key       string `json:"key"`
			Messages  int    `json:"messages"`
			Delivered int    `json:"delivered"`
		} `json:"groups"`
	} `json:"email"`
	SMS struct {
		Messages  int `json:"messages"`
		Delivered int `json:"delivered"`
		Groups    []struct {
			Key       string `json:"key"`
			Messages  int    `json:"messages"`
			Delivered int    `json:"delivered"`
		} `json:"groups"`
	} `json:"sms"`
	ManualEntries []struct {
		ID, Label, Category string
		AmountUSD           float64 `json:"amount_usd"`
	} `json:"manual_entries"`
	ManualMonthlyTotal float64 `json:"manual_monthly_total"`
	Buckets            []struct {
		Start          string `json:"start"`
		EmailSent      int    `json:"email_sent"`
		EmailDelivered int    `json:"email_delivered"`
		SMSMessages    int    `json:"sms_messages"`
		SMSDelivered   int    `json:"sms_delivered"`
	} `json:"buckets"`
}

func TestCostsOverviewAndManualEntries(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	key := projectAndKey(t, d)
	var projectID string
	if err := d.DB.QueryRow(ctx, `SELECT id FROM projects WHERE slug = 'acme'`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(ctx, `INSERT INTO emails (id, project_id, status, sender, subject, provider)
		VALUES ('em_cost1', $1, 'delivered', 'Billing <billing@acme.test>', 'Invoice', 'ses')`, projectID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.RecordEvent(ctx, projectID, "email.sent", "email", "em_cost1", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.RecordEvent(ctx, projectID, "email.delivered", "email", "em_cost1", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(ctx, `INSERT INTO sms_senders (id, project_id, kind, name, enabled) VALUES ('smsnd_cost1', $1, 'sns', 'Invico SMS', true)`, projectID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(ctx, `INSERT INTO sms_messages (id, project_id, sender_id, to_number, body, status)
		VALUES ('sms_cost1', $1, 'smsnd_cost1', '+420777000111', 'Reminder', 'delivered')`, projectID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(ctx, `INSERT INTO sms_messages (id, project_id, sender_id, to_number, body, status)
		VALUES ('sms_cost2', $1, 'smsnd_cost1', '+420777000112', 'Queued', 'queued')`, projectID); err != nil {
		t.Fatal(err)
	}
	r := New(d)

	rec := jsonRequest(t, r, "GET", "/v1/costs?range=24h", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get costs: %d %s", rec.Code, rec.Body)
	}
	var out costsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Range != "24h" || out.Email.Messages != 1 || out.Email.Delivered != 1 || len(out.Email.Groups) != 1 || out.Email.Groups[0].Key != "ses" {
		t.Fatalf("email costs: %+v", out.Email)
	}
	if out.SMS.Messages != 1 || out.SMS.Delivered != 1 || len(out.SMS.Groups) != 1 || out.SMS.Groups[0].Key != "sns" {
		t.Fatalf("sms costs: %+v", out.SMS)
	}
	if len(out.Buckets) != 24 {
		t.Fatalf("buckets = %d, want 24", len(out.Buckets))
	}
	emailSent, smsDelivered := 0, 0
	for _, b := range out.Buckets {
		emailSent += b.EmailSent
		smsDelivered += b.SMSDelivered
	}
	if emailSent != 1 || smsDelivered != 1 {
		t.Fatalf("bucket sums email=%d sms=%d, want 1/1", emailSent, smsDelivered)
	}

	rec = jsonRequest(t, r, "GET", "/v1/costs?range=week", key, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid range: %d %s", rec.Code, rec.Body)
	}

	rec = jsonRequest(t, r, "POST", "/v1/costs/entries", key, map[string]any{"label": "App server", "category": "hosting", "amount_usd": 12.345}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create entry: %d %s", rec.Code, rec.Body)
	}
	var entry struct {
		ID        string  `json:"id"`
		Label     string  `json:"label"`
		Category  string  `json:"category"`
		AmountUSD float64 `json:"amount_usd"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	if entry.ID == "" || entry.Label != "App server" || entry.Category != "hosting" || entry.AmountUSD != 12.35 {
		t.Fatalf("entry = %+v", entry)
	}
	rec = jsonRequest(t, r, "POST", "/v1/costs/entries", key, map[string]any{"label": "", "amount_usd": 5}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid entry: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/costs/entries", key, map[string]any{"label": "Bad category", "category": "nope", "amount_usd": 5}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid category: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/costs/entries/"+entry.ID, key, map[string]any{"label": "Server + DB", "category": "other", "amount_usd": 20}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("update entry: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/costs?range=30d", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get costs after update: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.ManualEntries) != 1 || out.ManualEntries[0].Label != "Server + DB" || out.ManualMonthlyTotal != 20 {
		t.Fatalf("manual entries: %+v total=%v", out.ManualEntries, out.ManualMonthlyTotal)
	}
	rec = jsonRequest(t, r, "DELETE", "/v1/costs/entries/"+entry.ID, key, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete entry: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "DELETE", "/v1/costs/entries/"+entry.ID, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete missing entry: %d %s", rec.Code, rec.Body)
	}

	// The legacy read-only bundle may inspect costs but not mutate them.
	_, readKey, err := d.Store.CreateAPIKey(ctx, projectID, "reader", []apikey.Scope{apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/costs", readKey, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("read key get costs: %d %s", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/costs/entries", readKey, map[string]any{"label": "X", "amount_usd": 1}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("read key create entry: %d %s", rec.Code, rec.Body)
	}
}
