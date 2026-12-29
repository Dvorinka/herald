package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestSMSTemplatesVersionsScheduledAndCancel(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	sender := createAndroidSender(t, r, key, map[string]any{"min_interval_seconds": 3600})

	rec := jsonRequest(t, r, "POST", "/v1/sms/templates", key, map[string]any{"name": "Code", "body": "Your code is {{code}}"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create template: %d %s", rec.Code, rec.Body)
	}
	var tpl struct {
		ID        string   `json:"id"`
		Version   int      `json:"version"`
		Variables []string `json:"variables"`
	}
	decodeSMS(t, rec, &tpl)
	if tpl.ID == "" || tpl.Version != 1 || len(tpl.Variables) != 1 || tpl.Variables[0] != "code" {
		t.Fatalf("template: %+v", tpl)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/sms/templates/"+tpl.ID, key, map[string]any{"body": "New code {{code}} for {{name}}"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("update template: %d %s", rec.Code, rec.Body)
	}
	var updated struct {
		Version int `json:"version"`
	}
	decodeSMS(t, rec, &updated)
	if updated.Version != 2 {
		t.Fatalf("updated version = %d, want 2", updated.Version)
	}
	rec = jsonRequest(t, r, "GET", "/v1/sms/templates/"+tpl.ID+"/versions", key, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"version":2`) || !strings.Contains(rec.Body.String(), `"version":1`) {
		t.Fatalf("versions: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/sms/templates/"+tpl.ID+"/preview", key, map[string]any{"variables": map[string]string{"code": "42", "name": "Ada"}}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "New code 42 for Ada") {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body)
	}
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages", key, map[string]any{
		"to": "+14155550132", "template_id": tpl.ID, "variables": map[string]string{"code": "42", "name": "Ada"}, "scheduled_at": future,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("send template scheduled: %d %s", rec.Code, rec.Body)
	}
	var msg struct {
		ID           string `json:"id"`
		Body         string `json:"body"`
		Status       string `json:"status"`
		TemplateID   string `json:"template_id"`
		TemplateVers int    `json:"template_version"`
		ScheduledAt  string `json:"scheduled_at"`
		SenderID     string `json:"sender_id"`
	}
	decodeSMS(t, rec, &msg)
	if msg.Status != "scheduled" || msg.Body != "New code 42 for Ada" || msg.TemplateID != tpl.ID || msg.TemplateVers != 2 || msg.ScheduledAt == "" || msg.SenderID != sender.ID {
		t.Fatalf("scheduled template message: %+v", msg)
	}
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages/"+msg.ID+"/cancel", key, map[string]any{}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"canceled"`) {
		t.Fatalf("cancel scheduled: %d %s", rec.Code, rec.Body)
	}
	// Promotion moves a still-scheduled due row to queued and emits sms.queued.
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages", key, map[string]any{
		"to": "+14155550132", "body": "due soon", "scheduled_at": time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339),
	}, nil)
	var due struct {
		ID string `json:"id"`
	}
	decodeSMS(t, rec, &due)
	if _, err := d.DB.Exec(context.Background(), `UPDATE sms_messages SET scheduled_at = now() - interval '1 minute' WHERE id = $1`, due.ID); err != nil {
		t.Fatal(err)
	}
	n, err := d.Store.PromoteDueScheduledSMS(context.Background())
	if err != nil || n < 1 {
		t.Fatalf("promote due: n=%d err=%v", n, err)
	}
	got, err := d.Store.GetSMSMessage(context.Background(), projectAndKeyProject(t, d, key), due.ID)
	if err != nil || got.Status != "queued" {
		t.Fatalf("promoted message status=%q err=%v", got.Status, err)
	}
}

// projectAndKeyProject resolves the project id behind an API key in tests.
func projectAndKeyProject(t *testing.T, d Deps, key string) string {
	t.Helper()
	var id string
	if err := d.DB.QueryRow(context.Background(), `SELECT project_id FROM api_keys ORDER BY created_at LIMIT 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestSMSBatchBroadcastAndLookup(t *testing.T) {
	d := deps(testdb.New(t))
	guard, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	d.WebhookGuard = guard
	key := projectAndKey(t, d)
	r := New(d)
	createAndroidSender(t, r, key, map[string]any{"min_interval_seconds": 3600})

	// Suppressed number is recorded-only in batch and gated in broadcasts.
	ctx := context.Background()
	var projectID string
	if err := d.DB.QueryRow(ctx, `SELECT project_id FROM api_keys ORDER BY created_at LIMIT 1`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	blocked := "+14155550199"
	if _, err := d.Store.CreateSuppression(ctx, projectID, "sms", &blocked, nil, "STOP", nil); err != nil {
		t.Fatal(err)
	}
	batch := map[string]any{"messages": []map[string]any{
		{"to": "+14155550132", "body": "hello"},
		{"to": blocked, "body": "blocked"},
		{"to": "+14155550133", "body": "later", "scheduled_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)},
		{"to": "bad", "body": "invalid"},
	}}
	rec := jsonRequest(t, r, "POST", "/v1/sms/batch", key, batch, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("batch: %d %s", rec.Code, rec.Body)
	}
	var br struct {
		Data []map[string]any `json:"data"`
	}
	decodeSMS(t, rec, &br)
	if len(br.Data) != 4 || br.Data[0]["status"] != "queued" || br.Data[1]["status"] != "suppressed" || br.Data[2]["status"] != "scheduled" || br.Data[3]["error"] == nil {
		t.Fatalf("batch results: %+v", br.Data)
	}

	// Broadcast: suppression gating and send.
	rec = jsonRequest(t, r, "POST", "/v1/sms/broadcasts", key, map[string]any{
		"name": "Launch", "body": "Big news", "recipients": []string{"+14155550132", blocked},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create broadcast: %d %s", rec.Code, rec.Body)
	}
	var bc struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Counts struct {
			Total, Pending int
		} `json:"counts"`
	}
	decodeSMS(t, rec, &bc)
	if bc.Status != "draft" || bc.Counts.Total != 2 || bc.Counts.Pending != 2 {
		t.Fatalf("broadcast: %+v", bc)
	}
	rec = jsonRequest(t, r, "POST", "/v1/sms/broadcasts/"+bc.ID+"/send", key, map[string]any{}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("send broadcast: %d %s", rec.Code, rec.Body)
	}
	var sent struct {
		Status string `json:"status"`
		Counts struct {
			Queued, Suppressed int
		} `json:"counts"`
		Recipients []struct {
			To, Status string
		} `json:"recipients"`
	}
	decodeSMS(t, rec, &sent)
	if sent.Status != "sending" || sent.Counts.Queued != 1 || sent.Counts.Suppressed != 1 {
		t.Fatalf("sent broadcast: %+v", sent)
	}
	rec = jsonRequest(t, r, "POST", "/v1/sms/broadcasts", key, map[string]any{"name": "Draft", "body": "x", "recipients": []string{"+14155550132"}, "scheduled_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("scheduled broadcast: %d %s", rec.Code, rec.Body)
	}
	var sched struct{ ID, Status string }
	decodeSMS(t, rec, &sched)
	rec = jsonRequest(t, r, "POST", "/v1/sms/broadcasts/"+sched.ID+"/cancel", key, map[string]any{}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"canceled"`) {
		t.Fatalf("cancel broadcast: %d %s", rec.Code, rec.Body)
	}

	// Offline E.164 validation, invalid input, and live Telnyx lookup.
	rec = jsonRequest(t, r, "POST", "/v1/sms/lookup", key, map[string]any{"number": "not-a-number"}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"valid":false`) {
		t.Fatalf("invalid lookup: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/sms/lookup", key, map[string]any{"number": "+420 778 701 838"}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"e164":"+420778701838"`) || !strings.Contains(rec.Body.String(), `"country_code":"CZ"`) || !strings.Contains(rec.Body.String(), `"source":"validation"`) {
		t.Fatalf("offline lookup: %d %s", rec.Code, rec.Body)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/v2/number_lookup/+14155550132" || req.Header.Get("Authorization") != "Bearer KEY" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
			"phone_number": "+14155550132", "country_code": "US",
			"carrier": map[string]any{"name": "Verizon", "type": "mobile"},
		}})
	}))
	defer srv.Close()
	rec = jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "telly", "kind": "telnyx", "from_number": "+15551230000",
		"credentials": map[string]any{"api_key": "KEY"},
		"config":      map[string]any{"base_url": srv.URL, "quiet_hours_start": "22:00", "quiet_hours_end": "06:00", "quiet_hours_timezone": "UTC"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create telnyx sender: %d %s", rec.Code, rec.Body)
	}
	var telnyx struct{ ID string }
	decodeSMS(t, rec, &telnyx)
	rec = jsonRequest(t, r, "POST", "/v1/sms/lookup", key, map[string]any{"number": "+14155550132", "sender_id": telnyx.ID}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"carrier":"Verizon"`) || !strings.Contains(rec.Body.String(), `"line_type":"mobile"`) || !strings.Contains(rec.Body.String(), `"source":"telnyx"`) {
		t.Fatalf("telnyx lookup: %d %s", rec.Code, rec.Body)
	}
	// Invalid quiet hours reject.
	rec = jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "bad quiet", "kind": "android", "config": map[string]any{"quiet_hours_start": "25:00", "quiet_hours_end": "06:00"},
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid quiet hours: %d %s", rec.Code, rec.Body)
	}
}

func TestSMSQuietHours(t *testing.T) {
	snd := store.SMSSender{ConfigJSON: json.RawMessage(`{"quiet_hours_start":"22:00","quiet_hours_end":"06:00","quiet_hours_timezone":"UTC"}`)}
	quiet, until := snd.QuietUntil(time.Date(2026, 12, 25, 23, 0, 0, 0, time.UTC))
	if !quiet || until.Day() != 26 || until.Hour() != 6 {
		t.Fatalf("quiet at 23:00: quiet=%v until=%v", quiet, until)
	}
	quiet, _ = snd.QuietUntil(time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC))
	if quiet {
		t.Fatal("12:00 should not be quiet")
	}
}
