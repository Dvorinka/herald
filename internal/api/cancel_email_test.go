package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func sendScheduled(t *testing.T, h http.Handler, key string, at time.Time) string {
	t.Helper()
	rec := jsonRequest(t, h, "POST", "/v1/emails", key, map[string]any{
		"from": "Billing <billing@example.com>", "to": []string{"jordan@example.com"}, "subject": "Later",
		"text": "body", "scheduled_at": at.Format(time.RFC3339),
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send scheduled: %d %s", rec.Code, rec.Body)
	}
	var out struct{ ID, Status string }
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Status != "scheduled" {
		t.Fatalf("response %q err %v", rec.Body, err)
	}
	return out.ID
}

func TestCancelScheduledEmail(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	id := sendScheduled(t, r, key, time.Now().Add(time.Hour))

	rec := jsonRequest(t, r, "POST", "/v1/emails/"+id+"/cancel", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body)
	}
	var out struct{ ID, Status string }
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.ID != id || out.Status != "canceled" {
		t.Fatalf("cancel response %q err %v", rec.Body, err)
	}

	// Second cancel: no longer scheduled.
	rec = jsonRequest(t, r, "POST", "/v1/emails/"+id+"/cancel", key, nil, nil)
	if rec.Code != http.StatusConflict || !contains(rec.Body.String(), "email_not_cancellable") {
		t.Fatalf("re-cancel: %d %s", rec.Code, rec.Body)
	}

	// Event recorded.
	rec = jsonRequest(t, r, "GET", "/v1/events?subject_id="+id, key, nil, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), "email.canceled") {
		t.Fatalf("events: %d %s", rec.Code, rec.Body)
	}
}

func TestCancelQueuedEmailConflict(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	id := sendListedEmail(t, r, key, "jordan@example.com", "Now", nil) // queued

	rec := jsonRequest(t, r, "POST", "/v1/emails/"+id+"/cancel", key, nil, nil)
	if rec.Code != http.StatusConflict || !contains(rec.Body.String(), "email_not_cancellable") {
		t.Fatalf("cancel queued: %d %s", rec.Code, rec.Body)
	}
}

func TestCancelEmailCrossProject404(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	_, _, other, err := d.Store.CreateProject(context.Background(), "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	id := sendScheduled(t, r, key, time.Now().Add(time.Hour))

	// Other project's key (also a send-scoped key in its own project) sees nothing.
	rec := jsonRequest(t, r, "POST", "/v1/emails/"+id+"/cancel", other, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-project cancel: %d %s", rec.Code, rec.Body)
	}
	// Unknown id in the owning project is also 404.
	rec = jsonRequest(t, r, "POST", "/v1/emails/em_missing/cancel", key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing cancel: %d %s", rec.Code, rec.Body)
	}
	// And the email is still scheduled afterwards.
	var status string
	if err := d.DB.QueryRow(context.Background(), `SELECT status FROM emails WHERE id = $1`, id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "scheduled" {
		t.Fatalf("status = %q, want scheduled", status)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
