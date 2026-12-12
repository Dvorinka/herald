package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestGetWebhookDelivery(t *testing.T) {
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
	_, _, sendKey, err := d.Store.CreateProject(ctx, "sender", "Sender", []apikey.Scope{apikey.Send})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	ep, err := d.Store.CreateWebhookEndpoint(ctx, acme.ID, "https://example.com/hook", "Acme hook", []string{"email.*"}, nil, []byte("sealed"))
	if err != nil {
		t.Fatal(err)
	}
	ev, err := d.Store.RecordEvent(ctx, acme.ID, "email.queued", "email", "em_one", map[string]any{"detail": "x"})
	if err != nil {
		t.Fatal(err)
	}
	ds, _, err := d.Store.ListWebhookDeliveries(ctx, acme.ID, ep.ID, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 {
		t.Fatalf("seeded deliveries %+v, want one fanned out for %s", ds, ev.ID)
	}
	path := "/v1/webhook-deliveries/" + ds[0].ID

	bearer := func(k string) map[string]string { return map[string]string{"Authorization": "Bearer " + k} }
	rec, _ := do(t, r, "GET", path, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no key: %d, want 401", rec.Code)
	}
	if rec, body := do(t, r, "GET", path, bearer(sendKey)); rec.Code != http.StatusForbidden || body.Error.Code != "forbidden" {
		t.Fatalf("send-only key: %d %q, want 403 forbidden (needs read)", rec.Code, body.Error.Code)
	}

	var out struct {
		ID            string            `json:"id"`
		EndpointID    string            `json:"endpoint_id"`
		EventID       string            `json:"event_id"`
		EventType     string            `json:"event_type"`
		Status        string            `json:"status"`
		Attempts      []json.RawMessage `json:"attempts"`
		MaxAttempts   int               `json:"max_attempts"`
		NextAttemptAt *string           `json:"next_attempt_at"`
		CreatedAt     string            `json:"created_at"`
		RequestBody   string            `json:"request_body"`
		ResponseBody  *string           `json:"response_body"`
	}
	for _, key := range []string{acmeKey, readKey} {
		rec, _ := do(t, r, "GET", path, bearer(key))
		if rec.Code != http.StatusOK {
			t.Fatalf("read key: %d %s, want 200", rec.Code, rec.Body)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.ID != ds[0].ID || out.EndpointID != ep.ID || out.EventID != ev.ID || out.EventType != "email.queued" {
			t.Fatalf("delivery %+v, want id %s endpoint %s event %s email.queued", out, ds[0].ID, ep.ID, ev.ID)
		}
		if out.Status != "pending" || out.MaxAttempts != 8 || out.Attempts == nil || len(out.Attempts) != 0 || out.RequestBody == "" || out.ResponseBody != nil || out.CreatedAt == "" {
			t.Fatalf("delivery %+v, want pending, 8 max attempts, no attempts yet, a request body and no response", out)
		}
	}

	// A foreign project's key does not see the delivery, and an unknown id
	// is the same 404.
	rec, body := do(t, r, "GET", path, bearer(globexKey))
	if rec.Code != http.StatusNotFound || body.Error.Code != "not_found" {
		t.Fatalf("foreign delivery: %d %q, want 404 not_found", rec.Code, body.Error.Code)
	}
	rec, body = do(t, r, "GET", "/v1/webhook-deliveries/wd_unknown", bearer(acmeKey))
	if rec.Code != http.StatusNotFound || body.Error.Code != "not_found" {
		t.Fatalf("unknown delivery: %d %q, want 404 not_found", rec.Code, body.Error.Code)
	}

	// The replay route beside :id still dispatches.
	rec, _ = do(t, r, "POST", path+"/replay", bearer(acmeKey))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("replay beside get: %d %s, want 202", rec.Code, rec.Body)
	}
}
