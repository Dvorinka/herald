package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestSandboxSimulationOutcomes(t *testing.T) {
	d := deps(testdb.New(t))
	admin := projectAndKey(t, d)
	r := New(d)
	ctx := context.Background()

	cases := []struct {
		outcome string
		status  string
		events  []string
	}{
		{"delivered", "delivered", []string{"email.test", "email.sent", "email.delivered"}},
		{"delayed", "delayed", []string{"email.test", "email.sent", "email.delayed"}},
		{"bounced", "bounced", []string{"email.test", "email.sent", "email.bounced"}},
		{"complained", "complained", []string{"email.test", "email.sent", "email.delivered", "email.complained"}},
		{"failed", "failed", []string{"email.test", "email.failed"}},
		{"suppressed", "suppressed", []string{"email.test", "email.suppressed"}},
	}
	for _, tc := range cases {
		rec := jsonRequest(t, r, "POST", "/v1/sandbox/simulate", admin, map[string]any{"outcome": tc.outcome}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("simulate %s: %d %s", tc.outcome, rec.Code, rec.Body)
		}
		var out struct {
			ID      string `json:"id"`
			Status  string `json:"status"`
			Mode    string `json:"mode"`
			Outcome string `json:"outcome"`
			Events  []struct {
				Type      string `json:"type"`
				Detail    string `json:"detail"`
				CreatedAt string `json:"created_at"`
			} `json:"events"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode simulate %s: %v", tc.outcome, err)
		}
		if out.ID == "" || out.Status != tc.status || out.Mode != "test" || out.Outcome != tc.outcome {
			t.Fatalf("simulate %s response = %+v", tc.outcome, out)
		}
		if len(out.Events) != len(tc.events) {
			t.Fatalf("simulate %s events = %+v, want %v", tc.outcome, out.Events, tc.events)
		}
		for i, ev := range out.Events {
			if ev.Type != tc.events[i] || ev.Detail == "" || ev.CreatedAt == "" {
				t.Fatalf("simulate %s event %d = %+v, want type %s", tc.outcome, i, ev, tc.events[i])
			}
		}

		rec = jsonRequest(t, r, "GET", "/v1/emails/"+out.ID, admin, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("get simulated %s: %d %s", tc.outcome, rec.Code, rec.Body)
		}
		var email struct {
			Status string   `json:"status"`
			Mode   string   `json:"mode"`
			To     []string `json:"to"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &email); err != nil || email.Status != tc.status || email.Mode != "test" || len(email.To) != 1 || email.To[0] != tc.outcome+"@herald.test" {
			t.Fatalf("simulated %s email = %+v err=%v", tc.outcome, email, err)
		}

		var simulated int
		if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM events WHERE project_id = (SELECT project_id FROM emails WHERE id = $1) AND subject_id = $1 AND data->>'simulated' = 'true' AND data->>'outcome' = $2`, out.ID, tc.outcome).Scan(&simulated); err != nil || simulated != len(tc.events) {
			t.Fatalf("simulated %s event rows = %d err=%v, want %d", tc.outcome, simulated, err, len(tc.events))
		}
		var statusCounts int
		if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM emails WHERE id = $1 AND status = $2`, out.ID, tc.status).Scan(&statusCounts); err != nil || statusCounts != 1 {
			t.Fatalf("simulated %s status row = %d err=%v", tc.outcome, statusCounts, err)
		}
	}

	// Simulation never writes suppressions or leaves claimable outbox rows.
	var suppressions int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM suppressions`).Scan(&suppressions); err != nil || suppressions != 0 {
		t.Fatalf("suppressions after simulation = %d err=%v, want 0", suppressions, err)
	}
	if claimed, ok, err := d.Store.ClaimEmail(ctx, "smtp"); err != nil || ok {
		t.Fatalf("ClaimEmail after simulation = %+v ok=%v err=%v, want none", claimed, ok, err)
	}

	// A test-mode key with send scope can use the simulator; custom fields apply.
	testKey := createKeyThroughAPI(t, r, admin, map[string]any{
		"name": "sandbox", "scopes": []string{"send", "read"}, "mode": "test",
	})
	rec := jsonRequest(t, r, "POST", "/v1/sandbox/simulate", testKey.Key, map[string]any{
		"outcome": "delivered",
		"from":    "Billing <billing@example.test>",
		"to":      []string{"One@Example.com", "two@example.com"},
		"subject": "Custom simulation",
		"html":    "<p>Hello</p>",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("custom simulation: %d %s", rec.Code, rec.Body)
	}
	var custom struct {
		ID      string `json:"id"`
		Outcome string `json:"outcome"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &custom); err != nil {
		t.Fatalf("decode custom: %v", err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/emails/"+custom.ID, admin, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get custom simulation: %d %s", rec.Code, rec.Body)
	}
	var detail struct {
		From    string   `json:"from"`
		To      []string `json:"to"`
		Subject string   `json:"subject"`
		HTML    *string  `json:"html"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil || detail.From != "Billing <billing@example.test>" || detail.Subject != "Custom simulation" ||
		len(detail.To) != 2 || detail.To[0] != "one@example.com" || detail.To[1] != "two@example.com" || detail.HTML == nil || *detail.HTML != "<p>Hello</p>" {
		t.Fatalf("custom simulation detail = %+v err=%v", detail, err)
	}

	// A webhook subscribed to the delivered outcome receives a queued delivery.
	rec = jsonRequest(t, r, "POST", "/v1/webhook-endpoints", admin, map[string]any{
		"url": "https://example.com/hook", "events": []string{"email.delivered"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create webhook endpoint: %d %s", rec.Code, rec.Body)
	}
	var endpoint struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &endpoint); err != nil {
		t.Fatalf("decode endpoint: %v", err)
	}
	rec = jsonRequest(t, r, "POST", "/v1/sandbox/simulate", admin, map[string]any{"outcome": "delivered"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("simulate for webhook: %d %s", rec.Code, rec.Body)
	}
	var deliveries int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM webhook_deliveries WHERE endpoint_id = $1`, endpoint.ID).Scan(&deliveries); err != nil || deliveries != 1 {
		t.Fatalf("webhook deliveries after simulated delivered = %d err=%v, want 1", deliveries, err)
	}

	for _, tc := range []struct {
		name string
		body map[string]any
		code string
	}{
		{"missing outcome", map[string]any{}, "invalid_request"},
		{"bad outcome", map[string]any{"outcome": "opened"}, "invalid_request"},
		{"bad from", map[string]any{"outcome": "delivered", "from": "not an address"}, "invalid_sender"},
		{"bad to", map[string]any{"outcome": "delivered", "to": []string{"not-an-address"}}, "invalid_recipient"},
		{"newline subject", map[string]any{"outcome": "delivered", "subject": "a\nb"}, "invalid_subject"},
	} {
		rec := jsonRequest(t, r, "POST", "/v1/sandbox/simulate", admin, tc.body, nil)
		if rec.Code != http.StatusBadRequest || apiKeyErrorCode(t, rec) != tc.code {
			t.Fatalf("%s: %d %s, want 400 %s", tc.name, rec.Code, rec.Body, tc.code)
		}
	}

	// Clear sandbox removes simulated emails but preserves the event log.
	rec = jsonRequest(t, r, "POST", "/v1/emails/clear-sandbox", admin, nil, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), `"deleted":`) {
		t.Fatalf("clear sandbox after simulation: %d %s", rec.Code, rec.Body)
	}
	var remaining int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM emails WHERE mode = 'test'`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("test emails after clear = %d err=%v, want 0", remaining, err)
	}
	var events int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM events WHERE type = 'email.delivered' AND data->>'simulated' = 'true'`).Scan(&events); err != nil || events == 0 {
		t.Fatalf("simulated delivered events after clear = %d err=%v, want >0", events, err)
	}
}
