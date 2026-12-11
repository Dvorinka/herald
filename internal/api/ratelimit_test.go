package api

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestRateLimitReturns429WithRetryAfter(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	d.RateLimitKeyPerMinute = 2
	_, _, key, err := d.Store.CreateProject(context.Background(), "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	h := New(d)
	bearer := map[string]string{"Authorization": "Bearer " + key}

	for i := 0; i < 2; i++ {
		if rec, _ := do(t, h, "GET", "/v1/emails", bearer); rec.Code != http.StatusOK {
			t.Fatalf("request %d: %d %s, want allowed", i+1, rec.Code, rec.Body)
		}
	}
	rec, body := do(t, h, "GET", "/v1/emails", bearer)
	if rec.Code != http.StatusTooManyRequests || body.Error.Code != "rate_limited" {
		t.Fatalf("empty bucket: %d code=%q, want 429 rate_limited", rec.Code, body.Error.Code)
	}
	secs, err := strconv.Atoi(rec.Header().Get("Retry-After"))
	if err != nil || secs < 1 {
		t.Fatalf("Retry-After=%q, want whole seconds >= 1", rec.Header().Get("Retry-After"))
	}
}

func TestRateLimitDisabledByZero(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool) // zero rates in the shared test deps: no buckets exist
	_, _, key, err := d.Store.CreateProject(context.Background(), "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	h := New(d)
	bearer := map[string]string{"Authorization": "Bearer " + key}
	for i := 0; i < 5; i++ {
		if rec, _ := do(t, h, "GET", "/v1/emails", bearer); rec.Code != http.StatusOK {
			t.Fatalf("request %d: %d, want allowed with limits disabled", i+1, rec.Code)
		}
	}
}
