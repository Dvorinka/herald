package api

import (
	"net/http"
	"strings"
	"testing"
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
