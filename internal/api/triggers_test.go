package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestTriggersAndIngest(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	proj, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	ensureTestDomain(t, d, proj.ID, "example.com")
	r := New(d)
	text := "Hi {{name}}, your {{plan}} plan is ready."
	tpl, err := d.Store.CreateTemplate(ctx, proj.ID, "welcome", "Welcome {{name}}", nil, &text, nil)
	if err != nil {
		t.Fatal(err)
	}
	topic, err := d.Store.CreateTopic(ctx, proj.ID, "Newsletter")
	if err != nil {
		t.Fatal(err)
	}

	mkTrigger := func(body map[string]any) map[string]any {
		t.Helper()
		rec := jsonRequest(t, r, "POST", "/v1/triggers", key, body, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create trigger %v: %d %s", body["name"], rec.Code, rec.Body)
		}
		return mustJSON[map[string]any](t, rec.Body.Bytes())
	}
	welcome := mkTrigger(map[string]any{
		"name": "welcome pro", "event_name": "user.signed_up",
		"filter":      map[string]any{"plan": "pro"},
		"template_id": tpl.ID, "from": "news@example.com",
	})
	mkTrigger(map[string]any{
		"name": "welcome later", "event_name": "invoice.overdue",
		"template_id": tpl.ID, "from": "news@example.com", "delay_seconds": 3600,
		"topic_id": topic.ID,
	})
	disabled := mkTrigger(map[string]any{
		"name": "welcome off", "event_name": "user.signed_up",
		"template_id": tpl.ID, "from": "news@example.com", "enabled": false,
	})
	_ = disabled

	// Ingest by email creates the contact; the free plan does not match.
	rec := jsonRequest(t, r, "POST", "/v1/events", key, map[string]any{
		"name": "user.signed_up", "email_address": "Ada <Ada@Example.com>",
		"properties": map[string]any{"name": "Ada", "plan": "free"},
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("ingest free: %d %s", rec.Code, rec.Body)
	}
	got := mustJSON[struct {
		ContactID string `json:"contact_id"`
		Triggered int    `json:"triggered"`
	}](t, rec.Body.Bytes())
	if got.Triggered != 0 || got.ContactID == "" {
		t.Fatalf("free ingest %+v", got)
	}
	adaID := got.ContactID

	// Reserved names and ambiguous identity are rejected.
	rec = jsonRequest(t, r, "POST", "/v1/events", key, map[string]any{
		"name": "email.sent", "contact_id": adaID,
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("reserved name: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/events", key, map[string]any{
		"name": "user.signed_up", "contact_id": adaID, "email_address": "ada@example.com",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("both ids: %d %s", rec.Code, rec.Body)
	}

	// Subscribe ada to the topic, then the pro event fires both rules that
	// match (filter passes; topic gate now passes for invoice.overdue).
	if _, err := d.Store.SetSubscription(ctx, proj.ID, adaID, topic.ID, "subscribed", store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "POST", "/v1/events", key, map[string]any{
		"name": "user.signed_up", "contact_id": adaID,
		"properties": map[string]any{"plan": "pro"},
	}, nil)
	got = mustJSON[struct {
		ContactID string `json:"contact_id"`
		Triggered int    `json:"triggered"`
	}](t, rec.Body.Bytes())
	if got.Triggered != 1 {
		t.Fatalf("pro ingest triggered %d, want 1 (disabled must not fire)", got.Triggered)
	}
	// Contact properties were merged at creation (name), event adds plan.
	var subject, bodyText, status string
	if err := d.DB.QueryRow(ctx, `SELECT subject, text, status FROM emails WHERE project_id = $1 AND tags @> '{"trigger":"`+welcome["id"].(string)+`"}'::jsonb`, proj.ID).Scan(&subject, &bodyText, &status); err != nil {
		t.Fatalf("trigger email: %v", err)
	}
	if subject != "Welcome Ada" || status != "queued" {
		t.Fatalf("trigger email subject %q status %q body %q", subject, status, bodyText)
	}

	// Delayed, topic-gated trigger: scheduled email.
	rec = jsonRequest(t, r, "POST", "/v1/events", key, map[string]any{
		"name": "invoice.overdue", "contact_id": adaID,
		"properties": map[string]any{"name": "Ada", "plan": "pro"},
	}, nil)
	got = mustJSON[struct {
		ContactID string `json:"contact_id"`
		Triggered int    `json:"triggered"`
	}](t, rec.Body.Bytes())
	if got.Triggered != 1 {
		t.Fatalf("overdue triggered %d, want 1", got.Triggered)
	}
	var scheduledStatus string
	var scheduledAt *string
	if err := d.DB.QueryRow(ctx, `SELECT status, scheduled_at::text FROM emails WHERE project_id = $1 AND status = 'scheduled'`, proj.ID).Scan(&scheduledStatus, &scheduledAt); err != nil {
		t.Fatalf("scheduled email: %v", err)
	}
	if scheduledAt == nil {
		t.Fatalf("scheduled email has no scheduled_at")
	}

	// Firings list shows the welcome trigger's email.
	rec = jsonRequest(t, r, "GET", "/v1/triggers/"+welcome["id"].(string)+"/firings", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("firings: %d %s", rec.Code, rec.Body)
	}
	firings := mustJSON[struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}](t, rec.Body.Bytes())
	if len(firings.Data) != 1 {
		t.Fatalf("firings %+v", firings)
	}

	// Duplicate trigger name conflicts.
	rec = jsonRequest(t, r, "POST", "/v1/triggers", key, map[string]any{
		"name": "welcome pro", "event_name": "user.signed_up",
		"template_id": tpl.ID, "from": "news@example.com",
	}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate trigger: %d %s", rec.Code, rec.Body)
	}
}
