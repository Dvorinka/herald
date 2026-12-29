package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

type instanceHealthBody struct {
	Status  string `json:"status"`
	Version string `json:"version"`
	Workers struct {
		Running int `json:"running"`
		Total   int `json:"total"`
	} `json:"workers"`
	QueueDepth       int   `json:"queue_depth"`
	OldestJobSeconds int64 `json:"oldest_job_seconds"`
}

func getInstanceHealth(t *testing.T, h http.Handler, token string) (int, instanceHealthBody) {
	t.Helper()
	rec := jsonRequest(t, h, "GET", "/v1/instance/health", token, nil, nil)
	var body instanceHealthBody
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("instance health json: %v", err)
		}
	}
	return rec.Code, body
}

func TestInstanceHealthReportsWorkersVersionAndDueQueue(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	d.Version = "0.2.0-dev"
	d.WorkersRunning, d.WorkersTotal = 2, 2
	ctx := context.Background()
	p, _, readKey, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Read})
	if err != nil {
		t.Fatal(err)
	}
	other, _, otherKey, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Read})
	if err != nil {
		t.Fatal(err)
	}
	_, _, sendKey, err := d.Store.CreateProject(ctx, "initech", "Initech", []apikey.Scope{apikey.Send})
	if err != nil {
		t.Fatal(err)
	}
	_, _, emptyKey, err := d.Store.CreateProject(ctx, "umbrella", "Umbrella", []apikey.Scope{apikey.Read})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	// Due work in acme: one queued email waiting 90 s, one scheduled email
	// whose time arrived, one due webhook delivery.
	now := time.Now()
	at := func(d time.Duration) time.Time { return now.Add(d) }
	ptr := func(t time.Time) *time.Time { return &t }
	seedEmail := func(id, projectID, status string, nextAttempt time.Time, scheduledAt *time.Time, createdAt time.Time) {
		t.Helper()
		if _, err := pool.Exec(ctx, `
			INSERT INTO emails (id, project_id, status, sender, subject, next_attempt_at, scheduled_at, created_at)
			VALUES ($1, $2, $3, 'Billing <billing@example.com>', 'Hi', $4, $5, $6)`,
			id, projectID, status, nextAttempt, scheduledAt, createdAt); err != nil {
			t.Fatalf("seed email %s: %v", id, err)
		}
	}
	seedEmail("em_due_old", p.ID, "queued", at(-time.Second), nil, at(-90*time.Second))
	seedEmail("em_due_sched", p.ID, "scheduled", at(-time.Second), ptr(at(-time.Minute)), at(-80*time.Second))
	// Not due: a backoff wait, a future schedule, a finished send.
	seedEmail("em_backoff", p.ID, "queued", at(time.Hour), nil, at(-2*time.Hour))
	seedEmail("em_future", p.ID, "scheduled", at(-time.Second), ptr(at(24*time.Hour)), at(-3*time.Hour))
	seedEmail("em_sent", p.ID, "sent", at(-time.Second), nil, at(-4*time.Hour))
	seedEmail("em_other", other.ID, "queued", at(-time.Second), nil, at(-5*time.Hour))

	ep, err := d.Store.CreateWebhookEndpoint(ctx, p.ID, "https://example.com/hook", "", []string{"email.sent"}, nil, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.Store.RecordEvent(ctx, p.ID, "email.sent", "email", "em_due_old", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Recording the event fans out a due delivery for the endpoint; age it
	// so it counts as the due delivery in the queue without ambiguity.
	if _, err := pool.Exec(ctx, `
		UPDATE webhook_deliveries SET next_attempt_at = $1, created_at = $2
		WHERE project_id = $3 AND endpoint_id = $4`,
		at(-10*time.Second), at(-70*time.Second), p.ID, ep.ID); err != nil {
		t.Fatalf("age webhook delivery: %v", err)
	}

	if code, _ := getInstanceHealth(t, r, ""); code != http.StatusUnauthorized {
		t.Fatalf("no key status=%d, want 401", code)
	}
	if code, _ := getInstanceHealth(t, r, sendKey); code != http.StatusForbidden {
		t.Fatalf("send-only key status=%d, want 403", code)
	}

	code, body := getInstanceHealth(t, r, readKey)
	if code != http.StatusOK {
		t.Fatalf("status=%d, want 200", code)
	}
	if body.Status != "healthy" || body.Version != "0.2.0-dev" || body.Workers.Running != 2 || body.Workers.Total != 2 {
		t.Fatalf("health %+v, want healthy 0.2.0-dev workers 2/2", body)
	}
	if body.QueueDepth != 3 {
		t.Fatalf("queue_depth=%d, want 3 (queued + due scheduled + due delivery)", body.QueueDepth)
	}
	if body.OldestJobSeconds < 85 || body.OldestJobSeconds > 120 {
		t.Fatalf("oldest_job_seconds=%d, want about 90", body.OldestJobSeconds)
	}

	// The other project only sees its own queue.
	code, body = getInstanceHealth(t, r, otherKey)
	if code != http.StatusOK || body.QueueDepth != 1 {
		t.Fatalf("other project status=%d queue_depth=%d, want 200/1", code, body.QueueDepth)
	}

	// An empty queue reports depth and oldest age of zero.
	code, body = getInstanceHealth(t, r, emptyKey)
	if code != http.StatusOK || body.QueueDepth != 0 || body.OldestJobSeconds != 0 {
		t.Fatalf("empty project status=%d queue_depth=%d oldest=%d, want 200/0/0", code, body.QueueDepth, body.OldestJobSeconds)
	}

	// Worker status follows the counts the process reported at startup.
	degraded := deps(pool)
	degraded.WorkersRunning, degraded.WorkersTotal = 1, 2
	if _, body := getInstanceHealth(t, New(degraded), readKey); body.Status != "degraded" {
		t.Fatalf("1/2 workers status=%q, want degraded", body.Status)
	}
	down := deps(pool)
	if _, body := getInstanceHealth(t, New(down), readKey); body.Status != "down" || body.Version != "dev" {
		t.Fatalf("no workers status=%q version=%q, want down/dev", body.Status, body.Version)
	}
}

func TestInstanceChangelogAuthAndReleases(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	d.Version = "1.12.0"
	ctx := context.Background()
	_, _, readKey, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Read})
	if err != nil {
		t.Fatal(err)
	}
	_, _, sendKey, err := d.Store.CreateProject(ctx, "initech", "Initech", []apikey.Scope{apikey.Send})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	if rec := jsonRequest(t, r, "GET", "/v1/instance/changelog", "", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no key status=%d, want 401", rec.Code)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/instance/changelog", sendKey, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("send-only key status=%d, want 403", rec.Code)
	}
	rec := jsonRequest(t, r, "GET", "/v1/instance/changelog", readKey, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s, want 200", rec.Code, rec.Body.String())
	}
	var body struct {
		CurrentVersion string `json:"current_version"`
		ReleasesURL    string `json:"releases_url"`
		Releases       []struct {
			Version  string `json:"version"`
			Sections []struct {
				Heading string   `json:"heading"`
				Items   []string `json:"items"`
			} `json:"sections"`
		} `json:"releases"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("changelog json: %v", err)
	}
	if body.CurrentVersion != "1.12.0" {
		t.Fatalf("current_version=%q, want 1.12.0", body.CurrentVersion)
	}
	if body.ReleasesURL != "https://github.com/Dvorinka/herald/releases" {
		t.Fatalf("releases_url=%q", body.ReleasesURL)
	}
	seen := map[string]int{}
	for _, rel := range body.Releases {
		seen[rel.Version] = len(rel.Sections)
	}
	if seen["v1.12.0"] == 0 || seen["v1.11.0"] == 0 {
		t.Fatalf("expected v1.12.0 and v1.11.0 with sections, got %+v", seen)
	}
}
