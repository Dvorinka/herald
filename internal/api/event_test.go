package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestGetEvent(t *testing.T) {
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

	ev, err := d.Store.RecordEvent(ctx, acme.ID, "email.queued", "email", "em_one", map[string]any{"detail": "x"})
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/events/" + ev.ID

	bearer := func(k string) map[string]string { return map[string]string{"Authorization": "Bearer " + k} }
	rec, _ := do(t, r, "GET", path, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no key: %d, want 401", rec.Code)
	}
	if rec, body := do(t, r, "GET", path, bearer(sendKey)); rec.Code != http.StatusForbidden || body.Error.Code != "forbidden" {
		t.Fatalf("send-only key: %d %q, want 403 forbidden (needs read)", rec.Code, body.Error.Code)
	}

	var out struct {
		ID        string `json:"id"`
		Type      string `json:"type"`
		SubjectID string `json:"subject_id"`
		Detail    string `json:"detail"`
		CreatedAt string `json:"created_at"`
	}
	for _, key := range []string{acmeKey, readKey} {
		rec, _ := do(t, r, "GET", path, bearer(key))
		if rec.Code != http.StatusOK {
			t.Fatalf("read key: %d %s, want 200", rec.Code, rec.Body)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.ID != ev.ID || out.Type != "email.queued" || out.SubjectID != "em_one" || out.Detail != "x" || out.CreatedAt == "" {
			t.Fatalf("event %+v, want id %s email.queued for em_one with detail x", out, ev.ID)
		}
	}

	// A foreign project's key does not see the event, and an unknown id
	// is the same 404.
	rec, body := do(t, r, "GET", path, bearer(globexKey))
	if rec.Code != http.StatusNotFound || body.Error.Code != "not_found" {
		t.Fatalf("foreign event: %d %q, want 404 not_found", rec.Code, body.Error.Code)
	}
	rec, body = do(t, r, "GET", "/v1/events/ev_unknown", bearer(acmeKey))
	if rec.Code != http.StatusNotFound || body.Error.Code != "not_found" {
		t.Fatalf("unknown event: %d %q, want 404 not_found", rec.Code, body.Error.Code)
	}
}
