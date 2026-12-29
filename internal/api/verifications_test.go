package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestVerificationsEmailSMSLifecycleAndGuards(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	d := deps(pool)
	p, _, liveKey, err := d.Store.CreateProject(ctx, "otp", "OTP", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	ensureTestDomain(t, d, p.ID, "mail.example.test")
	_, testKey, err := d.Store.CreateAPIKey(ctx, p.ID, "test-otp", []apikey.Scope{apikey.VerificationsRead, apikey.VerificationsWrite}, apikey.Test)
	if err != nil {
		t.Fatal(err)
	}
	_, legacySendKey, err := d.Store.CreateAPIKey(ctx, p.ID, "legacy-send", []apikey.Scope{apikey.Send}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	_, _, otherKey, err := d.Store.CreateProject(ctx, "other-otp", "Other", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	// Legacy send bundle must NOT imply verifications:write.
	if rec := jsonRequest(t, r, "POST", "/v1/verifications", legacySendKey, map[string]any{"channel": "email", "to": "a@b.test", "from": "noreply@mail.test"}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("legacy send status = %d, want 403", rec.Code)
	}

	// Test-mode email verification exposes test_code and dispatches a test email (never live).
	rec := jsonRequest(t, r, "POST", "/v1/verifications", testKey, map[string]any{
		"channel":      "email",
		"to":           "Alice@Example.test",
		"from":         "Auth <auth@mail.example.test>",
		"brand_name":   "Acme",
		"code_length":  6,
		"max_attempts": 2,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create test email verification = %d: %s", rec.Code, rec.Body.String())
	}
	var created struct {
		ID        string  `json:"id"`
		To        string  `json:"to"`
		Status    string  `json:"status"`
		MessageID *string `json:"message_id"`
		TestCode  string  `json:"test_code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.To != "alice@example.test" || created.Status != "pending" || created.MessageID == nil || len(created.TestCode) != 6 {
		t.Fatalf("unexpected created verification: %+v", created)
	}

	// Wrong code increments attempts -> still pending with 1 remaining.
	rec = jsonRequest(t, r, "POST", "/v1/verifications/"+created.ID+"/check", testKey, map[string]any{"code": "000000"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("check wrong = %d: %s", rec.Code, rec.Body.String())
	}
	var chk struct {
		Status            string `json:"status"`
		Valid             bool   `json:"valid"`
		Attempts          int    `json:"attempts"`
		RemainingAttempts int    `json:"remaining_attempts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &chk); err != nil {
		t.Fatal(err)
	}
	if chk.Valid || chk.Status != "pending" || chk.Attempts != 1 || chk.RemainingAttempts != 1 {
		t.Fatalf("unexpected wrong check: %+v", chk)
	}

	// Right code verifies cleanly.
	rec = jsonRequest(t, r, "POST", "/v1/verifications/"+created.ID+"/check", testKey, map[string]any{"code": created.TestCode}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("check right = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &chk); err != nil {
		t.Fatal(err)
	}
	if !chk.Valid || chk.Status != "verified" || chk.RemainingAttempts != 0 {
		t.Fatalf("unexpected valid check: %+v", chk)
	}

	// Live cross-project read returns 404.
	if rec := jsonRequest(t, r, "GET", "/v1/verifications/"+created.ID, otherKey, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-project get = %d, want 404", rec.Code)
	}

	// Live email verification NEVER returns test_code; extract code from stored email body.
	rec = jsonRequest(t, r, "POST", "/v1/verifications", liveKey, map[string]any{
		"channel":      "email",
		"to":           "bob@example.test",
		"from":         "Auth <auth@mail.example.test>",
		"max_attempts": 1,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create live verification = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "test_code") {
		t.Fatalf("live response leaked test_code: %s", rec.Body.String())
	}
	var liveCreated struct {
		ID        string `json:"id"`
		MessageID string `json:"message_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &liveCreated); err != nil {
		t.Fatal(err)
	}
	em, err := d.Store.GetEmail(ctx, p.ID, liveCreated.MessageID)
	if err != nil || em.Text == nil {
		t.Fatalf("get dispatched email: %v", err)
	}
	if !regexp.MustCompile(`\b[0-9]{6}\b`).MatchString(*em.Text) {
		t.Fatalf("dispatched email missing 6-digit code: %q", *em.Text)
	}

	// Lockout after max_attempts=1 wrong guess.
	rec = jsonRequest(t, r, "POST", "/v1/verifications/"+liveCreated.ID+"/check", liveKey, map[string]any{"code": "999999"}, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &chk); err != nil {
		t.Fatal(err)
	}
	if chk.Valid || chk.Status != "failed" {
		t.Fatalf("expected failed lockout, got %+v", chk)
	}

	// Cancel rejects already-failed challenge with 409.
	if rec := jsonRequest(t, r, "POST", "/v1/verifications/"+liveCreated.ID+"/cancel", liveKey, nil, nil); rec.Code != http.StatusConflict {
		t.Fatalf("cancel resolved = %d, want 409", rec.Code)
	}

	// Expiry rejects pending challenge cleanly.
	if _, err := pool.Exec(ctx, `UPDATE verifications SET status = 'pending', attempts = 0, expires_at = $1 WHERE id = $2`, time.Now().Add(-time.Minute), liveCreated.ID); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "POST", "/v1/verifications/"+liveCreated.ID+"/check", liveKey, map[string]any{"code": "123456"}, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &chk); err != nil {
		t.Fatal(err)
	}
	if chk.Valid || chk.Status != "expired" {
		t.Fatalf("expected expired, got %+v", chk)
	}

	// Suppressed SMS recipient blocked with 422.
	supAddr := "+14155550199"
	if _, err := d.Store.CreateSuppression(ctx, p.ID, "sms", &supAddr, nil, "manual", nil); err != nil {
		t.Fatal(err)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/verifications", liveKey, map[string]any{"channel": "sms", "to": "+14155550199"}, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("suppressed sms = %d: %s", rec.Code, rec.Body.String())
	}

	// Burst limit: 5 pending ok, 6th returns 429.
	for i := range 5 {
		rec := jsonRequest(t, r, "POST", "/v1/verifications", testKey, map[string]any{"channel": "sms", "to": "+14155550123"}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("burst %d = %d: %s", i+1, rec.Code, rec.Body.String())
		}
	}
	if rec := jsonRequest(t, r, "POST", "/v1/verifications", testKey, map[string]any{"channel": "sms", "to": "+14155550123"}, nil); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("6th burst = %d, want 429", rec.Code)
	}
}

func TestVerificationBurstIsAtomicAndDailyCapped(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	d := deps(pool)
	p, _, _, err := d.Store.CreateProject(ctx, "otp-race", "OTP Race", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, testKey, err := d.Store.CreateAPIKey(ctx, p.ID, "test-otp", []apikey.Scope{apikey.VerificationsRead, apikey.VerificationsWrite}, apikey.Test)
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	// Eight concurrent requests for one destination must yield exactly the
	// five burst slots, not a stampede past the cap.
	const n = 8
	codes := make(chan int, n)
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := jsonRequest(t, r, "POST", "/v1/verifications", testKey, map[string]any{"channel": "sms", "to": "+14155550155"}, nil)
			codes <- rec.Code
		}()
	}
	wg.Wait()
	close(codes)
	created, limited := 0, 0
	for code := range codes {
		switch code {
		case http.StatusCreated:
			created++
		case http.StatusTooManyRequests:
			limited++
		default:
			t.Fatalf("unexpected concurrent burst code %d", code)
		}
	}
	if created != 5 || limited != 3 {
		t.Fatalf("concurrent burst: created=%d limited=%d, want 5 and 3", created, limited)
	}

	// Seed twenty challenges two hours old: outside the 10-minute burst
	// window, inside the 24-hour daily window.
	recipient := "+14155550156"
	for i := range 20 {
		if _, err := pool.Exec(ctx, `
			INSERT INTO verifications (id, project_id, mode, channel, recipient, code_hash, code_salt, status, max_attempts, expires_at, created_at)
			VALUES ($1, $2, 'test', 'sms', $3, '\x00'::bytea, '\x00'::bytea, 'failed', 5, now() + interval '1 hour', now() - interval '2 hours')`,
			fmt.Sprintf("ver_seed_%02d", i), p.ID, recipient); err != nil {
			t.Fatal(err)
		}
	}
	rec := jsonRequest(t, r, "POST", "/v1/verifications", testKey, map[string]any{"channel": "sms", "to": recipient}, nil)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "verification_rate_limited") {
		t.Fatalf("daily cap = %d %s, want 429 verification_rate_limited", rec.Code, rec.Body)
	}
	// Removing one old row leaves one slot for a new challenge, and the
	// next request is limited again.
	if _, err := pool.Exec(ctx, `DELETE FROM verifications WHERE id = 'ver_seed_00'`); err != nil {
		t.Fatal(err)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/verifications", testKey, map[string]any{"channel": "sms", "to": recipient}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("slot at daily boundary = %d %s, want 201", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/verifications", testKey, map[string]any{"channel": "sms", "to": recipient}, nil); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("after refill = %d %s, want 429", rec.Code, rec.Body)
	}
}
