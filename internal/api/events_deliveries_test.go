package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

type deliveryRow struct {
	ID         string `json:"id"`
	EndpointID string `json:"endpoint_id"`
	EventID    string `json:"event_id"`
	EventType  string `json:"event_type"`
	Status     string `json:"status"`
}

func TestEventDeliveriesByEvent(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	ctx := context.Background()
	acme, _, acmeKey, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	globex, _, globexKey, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	// One endpoint in acme subscribed to email.* and one in globex; the
	// acme event fans out only to the acme endpoint.
	ep, err := d.Store.CreateWebhookEndpoint(ctx, acme.ID, "https://example.com/hook", "Acme hook", []string{"email.*"}, nil, []byte("sealed"))
	if err != nil {
		t.Fatal(err)
	}
	ep2, err := d.Store.CreateWebhookEndpoint(ctx, acme.ID, "https://example.com/hook2", "Acme hook 2", []string{"email.*"}, nil, []byte("sealed"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.CreateWebhookEndpoint(ctx, globex.ID, "https://example.com/other", "Globex hook", []string{"email.*"}, nil, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	ev, err := d.Store.RecordEvent(ctx, acme.ID, "email.queued", "email", "em_one", map[string]any{"detail": "x"})
	if err != nil {
		t.Fatal(err)
	}
	// An event nobody subscribed to has no deliveries, but still exists.
	lonely, err := d.Store.RecordEvent(ctx, acme.ID, "domain.verified", "domain", "dom_one", nil)
	if err != nil {
		t.Fatal(err)
	}

	bearer := func(k string) map[string]string { return map[string]string{"Authorization": "Bearer " + k} }
	path := "/v1/events/" + ev.ID + "/deliveries"

	rec, _ := do(t, r, "GET", path, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no key: %d, want 401", rec.Code)
	}
	if _, _, sendKey, err := d.Store.CreateProject(ctx, "sender", "Sender", []apikey.Scope{apikey.Send}); err != nil {
		t.Fatal(err)
	} else if rec, body := do(t, r, "GET", path, bearer(sendKey)); rec.Code != http.StatusForbidden || body.Error.Code != "forbidden" {
		t.Fatalf("send-only key: %d %q, want 403 forbidden (needs read)", rec.Code, body.Error.Code)
	}

	var out struct {
		Data       []deliveryRow `json:"data"`
		NextCursor *string       `json:"next_cursor"`
	}
	rec, _ = do(t, r, "GET", path, bearer(acmeKey))
	if rec.Code != http.StatusOK {
		t.Fatalf("acme key: %d %s, want 200", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Data) != 2 {
		t.Fatalf("deliveries %+v, want two acme deliveries for %s", out.Data, ev.ID)
	}
	seen := map[string]bool{}
	for _, row := range out.Data {
		if row.EventID != ev.ID || row.EventType != "email.queued" {
			t.Fatalf("delivery %+v, want event %s email.queued", row, ev.ID)
		}
		seen[row.EndpointID] = true
	}
	if !seen[ep.ID] || !seen[ep2.ID] {
		t.Fatalf("deliveries %+v, want both acme endpoints %s and %s", out.Data, ep.ID, ep2.ID)
	}
	if out.NextCursor != nil {
		t.Fatalf("next_cursor %q, want null", *out.NextCursor)
	}

	// Paging: limit=1 leaves one row; the cursor resumes after it.
	rec, _ = do(t, r, "GET", path+"?limit=1", bearer(acmeKey))
	if rec.Code != http.StatusOK {
		t.Fatalf("limit=1: %d, want 200", rec.Code)
	}
	var page struct {
		Data       []deliveryRow `json:"data"`
		NextCursor *string       `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 1 || page.NextCursor == nil {
		t.Fatalf("limit=1 page %+v, want one row with a cursor", page)
	}
	// The resumed page is the other delivery, not the first one again.
	rec, _ = do(t, r, "GET", path+"?limit=1&cursor="+*page.NextCursor, bearer(acmeKey))
	if rec.Code != http.StatusOK {
		t.Fatalf("cursor page: %d %s, want 200", rec.Code, rec.Body)
	}
	var rest struct {
		Data []deliveryRow `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rest); err != nil {
		t.Fatal(err)
	}
	if len(rest.Data) != 1 || rest.Data[0].ID == page.Data[0].ID {
		t.Fatalf("cursor page %+v, want the other delivery", rest.Data)
	}

	// Unknown cursor is a 400, not an empty page.
	rec, body := do(t, r, "GET", path+"?cursor=wd_unknown", bearer(acmeKey))
	if rec.Code != http.StatusBadRequest || body.Error.Code != "invalid_cursor" {
		t.Fatalf("unknown cursor: %d %q, want 400 invalid_cursor", rec.Code, body.Error.Code)
	}

	// The globex key does not see acme's event, and vice versa.
	rec, body = do(t, r, "GET", path, bearer(globexKey))
	if rec.Code != http.StatusNotFound || body.Error.Code != "not_found" {
		t.Fatalf("foreign event: %d %q, want 404 not_found", rec.Code, body.Error.Code)
	}
	rec, body = do(t, r, "GET", "/v1/events/ev_unknown/deliveries", bearer(acmeKey))
	if rec.Code != http.StatusNotFound || body.Error.Code != "not_found" {
		t.Fatalf("unknown event: %d %q, want 404 not_found", rec.Code, body.Error.Code)
	}

	// An existing event with no subscribers is an empty list, not a 404.
	rec, _ = do(t, r, "GET", "/v1/events/"+lonely.ID+"/deliveries", bearer(acmeKey))
	if rec.Code != http.StatusOK {
		t.Fatalf("no deliveries: %d %s, want 200", rec.Code, rec.Body)
	}
	var empty struct {
		Data []deliveryRow `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &empty); err != nil {
		t.Fatal(err)
	}
	if len(empty.Data) != 0 {
		t.Fatalf("no deliveries: %+v, want empty", empty.Data)
	}

	// The stream route beside :id still dispatches (its handler is covered
	// by events_stream_test.go; here only the routing matters).
	rec, _ = do(t, r, "GET", "/v1/events/stream?after=ev_unknown", bearer(acmeKey))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("stream beside :id/deliveries: %d, want 400 from the stream handler", rec.Code)
	}
}
