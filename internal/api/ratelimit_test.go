package api

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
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

func bootstrapSessionProject(t *testing.T, d Deps, h http.Handler, slug string) (string, string) {
	t.Helper()
	boot, _, _ := doJSON(t, h, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	if boot.Code != http.StatusCreated {
		t.Fatalf("bootstrap: %d %s", boot.Code, boot.Body)
	}
	cookie, csrf := sessionCookie(t, boot), csrfCookie(t, boot)
	u, err := d.Store.UserByEmail(context.Background(), "sam@example.com")
	if err != nil {
		t.Fatal(err)
	}
	proj, _, _, err := d.Store.CreateProject(context.Background(), slug, slug, []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.AddMembership(context.Background(), proj.ID, u.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	return cookie, csrf
}

func TestSessionRateLimitReturns429WithRetryAfter(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	d.RateLimitKeyPerMinute = 2
	h := New(d)
	cookie, csrf := bootstrapSessionProject(t, d, h, "acme")
	header := map[string]string{"Herald-Project": "acme"}

	for i := 0; i < 2; i++ {
		if rec, _, _ := doSession(t, h, "GET", "/v1/emails", cookie, csrf, header); rec.Code != http.StatusOK {
			t.Fatalf("session request %d: %d %s, want allowed", i+1, rec.Code, rec.Body)
		}
	}
	rec, _, eb := doSession(t, h, "GET", "/v1/emails", cookie, csrf, header)
	if rec.Code != http.StatusTooManyRequests || eb.Error.Code != "rate_limited" {
		t.Fatalf("session empty bucket: %d code=%q, want 429 rate_limited", rec.Code, eb.Error.Code)
	}
	secs, err := strconv.Atoi(rec.Header().Get("Retry-After"))
	if err != nil || secs < 1 {
		t.Fatalf("Retry-After=%q, want whole seconds >= 1", rec.Header().Get("Retry-After"))
	}
}

func TestSessionOnlyRateLimitReturns429(t *testing.T) {
	orig := sessionRateLimit
	sessionRateLimit = store.RateLimit{KeyPerMinute: 2}
	t.Cleanup(func() { sessionRateLimit = orig })

	pool := testdb.New(t)
	d := deps(pool) // limiter zero on the v1 group; session-only limiter via var
	h := New(d)
	cookie, csrf := bootstrapSessionProject(t, d, h, "acme")

	for i := 0; i < 2; i++ {
		if rec, _, _ := doSession(t, h, "GET", "/v1/me", cookie, csrf, nil); rec.Code != http.StatusOK {
			t.Fatalf("me request %d: %d %s, want allowed", i+1, rec.Code, rec.Body)
		}
	}
	rec, _, eb := doSession(t, h, "GET", "/v1/me", cookie, csrf, nil)
	if rec.Code != http.StatusTooManyRequests || eb.Error.Code != "rate_limited" {
		t.Fatalf("me empty bucket: %d code=%q, want 429 rate_limited", rec.Code, eb.Error.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("429 without Retry-After")
	}
}

func setSessionProjectOverrides(t *testing.T, d Deps, slug string, keyPerMinute, projectPerMinute *int) {
	t.Helper()
	if _, err := d.Store.SetProjectRateLimits(context.Background(), slug, keyPerMinute, projectPerMinute, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
}

func TestSessionRateLimitHonoursStricterProjectOverride(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	d.RateLimitKeyPerMinute = 100
	d.RateLimitProjectPerMinute = 100
	h := New(d)
	cookie, csrf := bootstrapSessionProject(t, d, h, "acme")
	setSessionProjectOverrides(t, d, "acme", intPtr(2), intPtr(2))
	header := map[string]string{"Herald-Project": "acme"}

	for i := 0; i < 2; i++ {
		if rec, _, _ := doSession(t, h, "GET", "/v1/emails", cookie, csrf, header); rec.Code != http.StatusOK {
			t.Fatalf("session request %d: %d, want allowed under override 2", i+1, rec.Code)
		}
	}
	rec, _, eb := doSession(t, h, "GET", "/v1/emails", cookie, csrf, header)
	if rec.Code != http.StatusTooManyRequests || eb.Error.Code != "rate_limited" {
		t.Fatalf("session stricter override: %d code=%q, want 429 rate_limited", rec.Code, eb.Error.Code)
	}
}

func TestSessionRateLimitHonoursHigherProjectOverride(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	d.RateLimitKeyPerMinute = 2
	d.RateLimitProjectPerMinute = 2
	h := New(d)
	cookie, csrf := bootstrapSessionProject(t, d, h, "acme")
	setSessionProjectOverrides(t, d, "acme", intPtr(5), intPtr(5))
	header := map[string]string{"Herald-Project": "acme"}

	// Five allowed: the lower instance default (2) must not clamp the
	// higher stored override.
	for i := 0; i < 5; i++ {
		if rec, _, _ := doSession(t, h, "GET", "/v1/emails", cookie, csrf, header); rec.Code != http.StatusOK {
			t.Fatalf("session request %d: %d %s, want allowed under override 5", i+1, rec.Code, rec.Body)
		}
	}
	rec, _, eb := doSession(t, h, "GET", "/v1/emails", cookie, csrf, header)
	if rec.Code != http.StatusTooManyRequests || eb.Error.Code != "rate_limited" {
		t.Fatalf("session higher override exhausted: %d code=%q, want 429 rate_limited", rec.Code, eb.Error.Code)
	}
}

func TestSessionRateLimitHonoursZeroProjectOverride(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	d.RateLimitKeyPerMinute = 2
	d.RateLimitProjectPerMinute = 2
	h := New(d)
	cookie, csrf := bootstrapSessionProject(t, d, h, "acme")
	setSessionProjectOverrides(t, d, "acme", intPtr(0), intPtr(0))
	header := map[string]string{"Herald-Project": "acme"}

	for i := 0; i < 5; i++ {
		if rec, _, _ := doSession(t, h, "GET", "/v1/emails", cookie, csrf, header); rec.Code != http.StatusOK {
			t.Fatalf("session request %d: %d, want allowed with override 0 disabling both buckets", i+1, rec.Code)
		}
	}
}

func TestSessionRateLimitIsolatedPerProject(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	d.RateLimitKeyPerMinute = 10
	d.RateLimitProjectPerMinute = 100
	h := New(d)
	cookie, csrf := bootstrapSessionProject(t, d, h, "proj-a")
	u, err := d.Store.UserByEmail(context.Background(), "sam@example.com")
	if err != nil {
		t.Fatal(err)
	}
	projB, _, _, err := d.Store.CreateProject(context.Background(), "proj-b", "Proj B", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.AddMembership(context.Background(), projB.ID, u.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	setSessionProjectOverrides(t, d, "proj-a", intPtr(1), intPtr(100))
	setSessionProjectOverrides(t, d, "proj-b", intPtr(100), intPtr(100))

	hdrA := map[string]string{"Herald-Project": "proj-a"}
	hdrB := map[string]string{"Herald-Project": "proj-b"}
	if rec, _, _ := doSession(t, h, "GET", "/v1/emails", cookie, csrf, hdrA); rec.Code != http.StatusOK {
		t.Fatalf("proj-a 1st: %d, want 200", rec.Code)
	}
	if rec, _, eb := doSession(t, h, "GET", "/v1/emails", cookie, csrf, hdrA); rec.Code != http.StatusTooManyRequests || eb.Error.Code != "rate_limited" {
		t.Fatalf("proj-a 2nd: %d code=%q, want 429 rate_limited", rec.Code, eb.Error.Code)
	}
	if rec, _, _ := doSession(t, h, "GET", "/v1/emails", cookie, csrf, hdrB); rec.Code != http.StatusOK {
		t.Fatalf("proj-b: %d, want 200", rec.Code)
	}
	// Requesting proj-b with limit 100 must never refill proj-a's exhausted session bucket.
	if rec, _, eb := doSession(t, h, "GET", "/v1/emails", cookie, csrf, hdrA); rec.Code != http.StatusTooManyRequests || eb.Error.Code != "rate_limited" {
		t.Fatalf("proj-a after proj-b: %d code=%q, want 429 rate_limited", rec.Code, eb.Error.Code)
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
