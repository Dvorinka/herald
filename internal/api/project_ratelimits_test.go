package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

// rateLimitSetup mints a project with an admin key (the project-managing
// caller) and a send-only key in the same project.
func rateLimitSetup(t *testing.T, envKey, envProject int) (*Deps, http.Handler, string, string, string) {
	t.Helper()
	d := deps(testdb.New(t))
	d.RateLimitKeyPerMinute = envKey
	d.RateLimitProjectPerMinute = envProject
	p, _, adminKey, err := d.Store.CreateProject(context.Background(), "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, sendKey, err := d.Store.CreateAPIKey(context.Background(), p.ID, "sender", []apikey.Scope{apikey.Send, apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	return &d, New(d), p.ID, adminKey, sendKey
}

func bearer(key string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + key}
}

func TestProjectRateLimitsRoundTrip(t *testing.T) {
	_, h, _, adminKey, sendKey := rateLimitSetup(t, 0, 0)

	rec, out, _ := doJSON(t, h, http.MethodGet, "/v1/projects/acme/rate-limits", "", bearer(adminKey))
	if rec.Code != http.StatusOK {
		t.Fatalf("get defaults: %d %s, want 200", rec.Code, rec.Body)
	}
	if out["slug"] != "acme" || out["key_per_minute"] != nil || out["project_per_minute"] != nil {
		t.Fatalf("defaults = %v, want slug acme and explicit null overrides", out)
	}

	rec, out, _ = doJSON(t, h, http.MethodPut, "/v1/projects/acme/rate-limits", `{"key_per_minute":120,"project_per_minute":0}`, bearer(adminKey))
	if rec.Code != http.StatusOK {
		t.Fatalf("put overrides: %d %s, want 200", rec.Code, rec.Body)
	}
	if out["key_per_minute"] != float64(120) || out["project_per_minute"] != float64(0) {
		t.Fatalf("put overrides = %v, want 120 and 0", out)
	}

	// Full replace: an absent field clears that override.
	rec, out, _ = doJSON(t, h, http.MethodPut, "/v1/projects/acme/rate-limits", `{"project_per_minute":900}`, bearer(adminKey))
	if rec.Code != http.StatusOK || out["key_per_minute"] != nil || out["project_per_minute"] != float64(900) {
		t.Fatalf("put clear: %d %v, want null key and 900 project", rec.Code, out)
	}

	rec, _, eb := doJSON(t, h, http.MethodPut, "/v1/projects/acme/rate-limits", `{"key_per_minute":-1}`, bearer(adminKey))
	if rec.Code != http.StatusBadRequest || eb.Error.Code != "invalid_request" {
		t.Fatalf("negative: %d code=%q, want 400 invalid_request", rec.Code, eb.Error.Code)
	}

	rec, _, eb = doJSON(t, h, http.MethodPut, "/v1/projects/acme/rate-limits", `{`, bearer(adminKey))
	if rec.Code != http.StatusBadRequest || eb.Error.Code != "invalid_json" {
		t.Fatalf("bad json: %d code=%q, want 400 invalid_json", rec.Code, eb.Error.Code)
	}

	rec, _, eb = doJSON(t, h, http.MethodGet, "/v1/projects/nope/rate-limits", "", bearer(adminKey))
	if rec.Code != http.StatusNotFound || eb.Error.Code != "not_found" {
		t.Fatalf("unknown slug: %d code=%q, want 404 not_found", rec.Code, eb.Error.Code)
	}

	rec, _, eb = doJSON(t, h, http.MethodGet, "/v1/projects/acme/rate-limits", "", bearer(sendKey))
	if rec.Code != http.StatusForbidden || eb.Error.Code != "forbidden" {
		t.Fatalf("send scope: %d code=%q, want 403 forbidden", rec.Code, eb.Error.Code)
	}
}

// The override governs the bucket the next request spends from: raising the
// per-key limit above the instance default lets a fresh key spend more.
func TestProjectRateLimitOverrideRaisesEnvBucket(t *testing.T) {
	_, h, _, adminKey, sendKey := rateLimitSetup(t, 2, 0)
	if rec, _, _ := doJSON(t, h, http.MethodPut, "/v1/projects/acme/rate-limits", `{"key_per_minute":4}`, bearer(adminKey)); rec.Code != http.StatusOK {
		t.Fatalf("put: %d %s", rec.Code, rec.Body)
	}
	for i := 0; i < 4; i++ {
		if rec, _ := do(t, h, http.MethodGet, "/v1/emails", bearer(sendKey)); rec.Code != http.StatusOK {
			t.Fatalf("request %d: %d %s, want allowed under override 4", i+1, rec.Code, rec.Body)
		}
	}
	rec, body := do(t, h, http.MethodGet, "/v1/emails", bearer(sendKey))
	if rec.Code != http.StatusTooManyRequests || body.Error.Code != "rate_limited" {
		t.Fatalf("fifth request: %d code=%q, want 429 rate_limited", rec.Code, body.Error.Code)
	}
}

// 0 disables the bucket for the project even when the instance enables it.
func TestProjectRateLimitOverrideZeroDisables(t *testing.T) {
	_, h, _, adminKey, _ := rateLimitSetup(t, 2, 0)
	if rec, _, _ := doJSON(t, h, http.MethodPut, "/v1/projects/acme/rate-limits", `{"key_per_minute":0}`, bearer(adminKey)); rec.Code != http.StatusOK {
		t.Fatalf("put: %d %s", rec.Code, rec.Body)
	}
	for i := 0; i < 5; i++ {
		if rec, _ := do(t, h, http.MethodGet, "/v1/emails", bearer(adminKey)); rec.Code != http.StatusOK {
			t.Fatalf("request %d: %d, want allowed with override 0", i+1, rec.Code)
		}
	}
}

// An override can switch a bucket on when the instance default disables it.
func TestProjectRateLimitOverrideEnablesWhenEnvDisabled(t *testing.T) {
	_, h, _, adminKey, sendKey := rateLimitSetup(t, 0, 0)
	if rec, _, _ := doJSON(t, h, http.MethodPut, "/v1/projects/acme/rate-limits", `{"key_per_minute":2}`, bearer(adminKey)); rec.Code != http.StatusOK {
		t.Fatalf("put: %d %s", rec.Code, rec.Body)
	}
	for i := 0; i < 2; i++ {
		if rec, _ := do(t, h, http.MethodGet, "/v1/emails", bearer(sendKey)); rec.Code != http.StatusOK {
			t.Fatalf("request %d: %d, want allowed under override 2", i+1, rec.Code)
		}
	}
	rec, body := do(t, h, http.MethodGet, "/v1/emails", bearer(sendKey))
	if rec.Code != http.StatusTooManyRequests || body.Error.Code != "rate_limited" {
		t.Fatalf("third request: %d code=%q, want 429 rate_limited", rec.Code, body.Error.Code)
	}
}

// Clearing the override with nulls hands the bucket back to the instance
// default. Each phase uses a key whose bucket starts full, so spent tokens
// from the earlier phase cannot leak into the assertion.
func TestProjectRateLimitNullClearsOverride(t *testing.T) {
	d, h, projectID, adminKey, sendKey := rateLimitSetup(t, 2, 0)
	if rec, _, _ := doJSON(t, h, http.MethodPut, "/v1/projects/acme/rate-limits", `{"key_per_minute":0}`, bearer(adminKey)); rec.Code != http.StatusOK {
		t.Fatalf("put zero: %d %s", rec.Code, rec.Body)
	}
	for i := 0; i < 3; i++ {
		if rec, _ := do(t, h, http.MethodGet, "/v1/emails", bearer(sendKey)); rec.Code != http.StatusOK {
			t.Fatalf("disabled phase request %d: %d, want allowed", i+1, rec.Code)
		}
	}
	if rec, _, _ := doJSON(t, h, http.MethodPut, "/v1/projects/acme/rate-limits", `{}`, bearer(adminKey)); rec.Code != http.StatusOK {
		t.Fatalf("put clear: %d %s", rec.Code, rec.Body)
	}
	_, freshKey, err := d.Store.CreateAPIKey(context.Background(), projectID, "fresh", []apikey.Scope{apikey.Send, apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if rec, _ := do(t, h, http.MethodGet, "/v1/emails", bearer(freshKey)); rec.Code != http.StatusOK {
			t.Fatalf("cleared phase request %d: %d, want allowed by env 2", i+1, rec.Code)
		}
	}
	rec, body := do(t, h, http.MethodGet, "/v1/emails", bearer(freshKey))
	if rec.Code != http.StatusTooManyRequests || body.Error.Code != "rate_limited" {
		t.Fatalf("third cleared request: %d code=%q, want 429 from env default", rec.Code, body.Error.Code)
	}
}
