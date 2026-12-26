package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestMetricsExposition(t *testing.T) {
	r := New(deps(nil))
	if rec, _ := do(t, r, "GET", "/healthz", nil); rec.Code != http.StatusOK {
		t.Fatalf("healthz: %d", rec.Code)
	}
	rec, _ := do(t, r, "GET", "/metrics", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics: %d %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("content type %q", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`herald_http_requests_total{method="GET",route="/healthz",status="200"} 1`,
		`herald_http_request_duration_seconds_bucket{method="GET",route="/healthz",status="200",le="+Inf"} 1`,
		`herald_http_request_duration_seconds_count{method="GET",route="/healthz",status="200"} 1`,
		"go_goroutines ",
		"go_memstats_alloc_bytes ",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, `route="/metrics"`) {
		t.Fatalf("scrape must not count itself:\n%s", body)
	}
	// Unmatched paths collapse to one series - no per-path cardinality.
	if rec, _ := do(t, r, "POST", "/definitely-not-a-route-xyz", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown: %d", rec.Code)
	}
	rec, _ = do(t, r, "GET", "/metrics", nil)
	if !strings.Contains(rec.Body.String(), `route="unmatched",status="404"`) {
		t.Fatalf("unmatched series missing:\n%s", rec.Body)
	}
	if strings.Contains(rec.Body.String(), "definitely-not-a-route") {
		t.Fatalf("raw path leaked into a label:\n%s", rec.Body)
	}
}

// parseBuckets extracts one histogram series' finite bucket values and
// its _count from rendered exposition, keyed by the labels prefix.
func parseBuckets(t *testing.T, body, name, labels string) (finite []float64, count float64) {
	t.Helper()
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, name+"_bucket{"+labels) {
			fields := strings.Fields(line)
			v, err := strconv.ParseFloat(fields[len(fields)-1], 64)
			if err != nil {
				t.Fatalf("bucket value in %q: %v", line, err)
			}
			if !strings.Contains(line, `le="+Inf"`) {
				finite = append(finite, v)
			}
		}
		if strings.HasPrefix(line, name+"_count{"+labels+"}") {
			fields := strings.Fields(line)
			v, err := strconv.ParseFloat(fields[len(fields)-1], 64)
			if err != nil {
				t.Fatalf("count value in %q: %v", line, err)
			}
			count = v
		}
	}
	return finite, count
}

func assertHistogramShape(t *testing.T, body, name, labels string, wantCount float64) {
	t.Helper()
	finite, count := parseBuckets(t, body, name, labels)
	if count != wantCount {
		t.Fatalf("%s_count=%v, want %v\n%s", name, count, wantCount, body)
	}
	if len(finite) == 0 {
		t.Fatalf("no finite buckets for %s{%s}\n%s", name, labels, body)
	}
	for i, v := range finite {
		if v > count {
			t.Fatalf("bucket %d=%v exceeds _count %v (double-summed histogram?)\n%s", i, v, count, body)
		}
		if i > 0 && v < finite[i-1] {
			t.Fatalf("buckets not monotonically non-decreasing: %v\n%s", finite, body)
		}
	}
	if finite[len(finite)-1] > count {
		t.Fatalf("largest finite bucket %v exceeds _count %v", finite[len(finite)-1], count)
	}
}

func TestMetricsHistogramMonotonicAndBoundedByCount(t *testing.T) {
	m := newMetrics()
	durations := []time.Duration{
		1 * time.Millisecond, 3 * time.Millisecond, 7 * time.Millisecond,
		30 * time.Millisecond, 200 * time.Millisecond, 700 * time.Millisecond,
		3 * time.Second, 30 * time.Second, 2 * time.Millisecond, 4 * time.Second,
	}
	for _, d := range durations {
		m.observe("GET", "/v1/emails", 200, d)
	}
	for _, d := range durations[:3] {
		m.observe("POST", "/v1/emails", 201, d)
	}
	body := m.render(context.Background())
	assertHistogramShape(t, body, "herald_http_request_duration_seconds", `method="GET",route="/v1/emails",status="200"`, float64(len(durations)))
	assertHistogramShape(t, body, "herald_http_request_duration_seconds", `method="POST",route="/v1/emails",status="201"`, 3)
}

func TestMetricsQueueDepthAndAgeSeeded(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	_, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	var projectID string
	if err := pool.QueryRow(ctx, `SELECT id FROM projects WHERE slug = 'acme'`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	seed := []string{
		`INSERT INTO emails (id, project_id, status, sender, subject, created_at, next_attempt_at)
			VALUES ('em_old', $1, 'queued', 'a@example.com', 'old', now() - interval '90 seconds', now() - interval '90 seconds'),
			       ('em_new', $1, 'queued', 'a@example.com', 'new', now() - interval '5 seconds', now() - interval '5 seconds'),
			       ('em_sent', $1, 'sent', 'a@example.com', 'done', now() - interval '90 seconds', now())`,
		`INSERT INTO sms_messages (id, project_id, to_number, body, status, created_at, next_attempt_at)
			VALUES ('sms_old', $1, '+15550000001', 'hi', 'queued', now() - interval '30 seconds', now() - interval '30 seconds')`,
		`INSERT INTO push_messages (id, project_id, title, body, status, created_at, next_attempt_at)
			VALUES ('push_old', $1, 'hi', 'hi', 'queued', now() - interval '45 seconds', now() - interval '45 seconds')`,
	}
	for _, q := range seed {
		if _, err := pool.Exec(ctx, q, projectID); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
	}

	r := New(deps(pool))
	rec, _ := do(t, r, "GET", "/metrics", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics: %d %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`herald_queue_depth{channel="email"} 2`,
		`herald_queue_depth{channel="webhook"} 0`,
		`herald_queue_depth{channel="sms"} 1`,
		`herald_queue_depth{channel="push"} 1`,
		`herald_queue_depth{channel="voice"} 0`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics missing %q:\n%s", want, body)
		}
	}
	for channel, minAge := range map[string]float64{"email": 85, "sms": 25, "push": 40, "webhook": -1} {
		prefix := "herald_queue_oldest_age_seconds{channel=\"" + channel + "\"} "
		found := false
		for _, line := range strings.Split(body, "\n") {
			if strings.HasPrefix(line, prefix) {
				found = true
				age, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimPrefix(line, prefix)), 64)
				if err != nil {
					t.Fatalf("age value in %q: %v", line, err)
				}
				if age < minAge {
					t.Fatalf("channel=%s oldest age=%v, want >= %v", channel, age, minAge)
				}
			}
		}
		if !found {
			t.Fatalf("oldest age series for %s missing:\n%s", channel, body)
		}
	}
}

func TestMetricsProviderAttemptsAndDuration(t *testing.T) {
	m := NewMetrics()
	m.ObserveProviderAttempt("smtp", "sent", 12*time.Millisecond)
	m.ObserveProviderAttempt("smtp", "sent", 40*time.Millisecond)
	m.ObserveProviderAttempt("smtp", "transient_error", 300*time.Millisecond)
	m.ObserveProviderAttempt("ses", "permanent_error", 20*time.Millisecond)
	m.ObserveProviderAttempt("ses", "suppressed", 0)
	m.ObserveProviderAttempt("ses", "bogus_outcome", time.Second) // dropped: bounded labels

	d := deps(nil)
	d.Metrics = m
	r := New(d)
	rec, _ := do(t, r, "GET", "/metrics", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics: %d %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`herald_provider_attempts_total{provider="smtp",outcome="sent"} 2`,
		`herald_provider_attempts_total{provider="smtp",outcome="transient_error"} 1`,
		`herald_provider_attempts_total{provider="ses",outcome="permanent_error"} 1`,
		`herald_provider_attempts_total{provider="ses",outcome="suppressed"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "bogus_outcome") {
		t.Fatalf("unknown outcome leaked into a label:\n%s", body)
	}
	assertHistogramShape(t, body, "herald_provider_send_duration_seconds", `provider="smtp"`, 3)
	assertHistogramShape(t, body, "herald_provider_send_duration_seconds", `provider="ses"`, 2)
}

func TestMetricsDBPoolGauges(t *testing.T) {
	pool := testdb.New(t)
	r := New(deps(pool))
	rec, _ := do(t, r, "GET", "/metrics", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics: %d %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	for _, prefix := range []string{
		`herald_db_pool_conns{state="total"} `,
		`herald_db_pool_conns{state="idle"} `,
		`herald_db_pool_conns{state="acquired"} `,
		`herald_db_pool_max_conns `,
		`herald_db_pool_empty_acquire_total `,
	} {
		found := false
		for _, line := range strings.Split(body, "\n") {
			if strings.HasPrefix(line, prefix) {
				found = true
				v, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimPrefix(line, prefix)), 64)
				if err != nil {
					t.Fatalf("pool value in %q: %v", line, err)
				}
				if prefix == `herald_db_pool_max_conns ` && v <= 0 {
					t.Fatalf("max_conns=%v, want > 0 against a live pool", v)
				}
			}
		}
		if !found {
			t.Fatalf("pool series %q missing:\n%s", prefix, body)
		}
	}
}
