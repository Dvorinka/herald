package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestCallbackRateLimitPerIP(t *testing.T) {
	d := deps(testdb.New(t))
	d.CallbackRateLimitPerMinute = 3
	r := New(d)

	post := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/v1/providers/postmark/webhook/does-not-exist", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	// The bucket holds 3 tokens: the first three pass the limiter
	// (and 404 on the unknown provider row); the fourth is limited.
	for i := 0; i < 3; i++ {
		if rec := post(); rec.Code == http.StatusTooManyRequests {
			t.Fatalf("request %d unexpectedly rate limited: %s", i+1, rec.Body)
		}
	}
	rec := post()
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "rate_limited") {
		t.Fatalf("over-limit callback: %d %s, want 429 rate_limited", rec.Code, rec.Body)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("rate_limited response without Retry-After")
	}
	// A different client IP has its own bucket.
	req := httptest.NewRequest("POST", "/v1/providers/postmark/webhook/does-not-exist", strings.NewReader(`{}`))
	req.RemoteAddr = "203.0.113.9:4444"
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req)
	if rec2.Code == http.StatusTooManyRequests {
		t.Fatalf("different IP was limited by another client's bucket: %s", rec2.Body)
	}
}

func TestCallbackRateLimitDisabled(t *testing.T) {
	d := deps(testdb.New(t))
	r := New(d)
	for i := 0; i < 6; i++ {
		req := httptest.NewRequest("POST", "/v1/providers/postmark/webhook/does-not-exist", strings.NewReader(`{}`))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("request %d limited with limiter disabled (Deps zero)", i+1)
		}
	}
}
