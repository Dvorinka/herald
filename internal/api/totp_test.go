package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/testdb"
)

// doTotpSessionJSON is doSession with a JSON body, for the TOTP endpoints.
// Named distinctly from members_test.go doSessionJSON, whose argument order differs.
func doTotpSessionJSON(t *testing.T, h http.Handler, method, path, body, session, csrf string) (*httptest.ResponseRecorder, map[string]any, errorBody) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if session != "" {
		req.AddCookie(&http.Cookie{Name: "herald_session", Value: session})
	}
	if csrf != "" {
		req.AddCookie(&http.Cookie{Name: "herald_csrf", Value: csrf})
		req.Header.Set("X-Herald-CSRF", csrf)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("X-Request-Id") == "" {
		t.Fatalf("%s %s: %d without X-Request-Id", method, path, rec.Code)
	}
	var out map[string]any
	if rec.Code < 400 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil && rec.Code != http.StatusNoContent {
			t.Fatalf("%s %s: %d with a non-JSON body: %s", method, path, rec.Code, rec.Body)
		}
	}
	var eb errorBody
	if rec.Code >= 400 {
		if err := json.Unmarshal(rec.Body.Bytes(), &eb); err != nil || eb.Error.Code == "" {
			t.Fatalf("%s %s: %d with a body that is not herald's error shape: %s", method, path, rec.Code, rec.Body)
		}
	}
	return rec, out, eb
}

// wrongCode picks a six-digit code matching none of the accepted steps.
func wrongCode(raw []byte) string {
	accepted := map[string]bool{}
	step := totpStepAt(time.Now())
	for _, s := range []int64{step - 1, step, step + 1} {
		accepted[currentTotpCode(raw, s)] = true
	}
	for i := 0; i < 1000000; i++ {
		code := fmt.Sprintf("%06d", i)
		if !accepted[code] {
			return code
		}
	}
	return "000000"
}

func TestTotpCodeRFCVector(t *testing.T) {
	// RFC 6238 SHA-1 test: secret "12345678901234567890" at T=59s (step 1)
	// truncates to 94287082, so the six-digit form is 287082.
	if got := currentTotpCode([]byte("12345678901234567890"), 1); got != "287082" {
		t.Fatalf("code = %s, want 287082", got)
	}
}

func TestTotpEnrollConfirmLoginDisable(t *testing.T) {
	r := New(deps(testdb.New(t)))
	boot, _, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	cookie, csrf := sessionCookie(t, boot), csrfCookie(t, boot)

	loginWith := func(code string) (*httptest.ResponseRecorder, errorBody) {
		body := testLoginBody
		if code != "" {
			body = fmt.Sprintf(`{"email":"sam@example.com","password":"correct horse battery","totp_code":%q}`, code)
		}
		rec, _, eb := doJSON(t, r, "POST", "/v1/auth/login", body, nil)
		return rec, eb
	}

	// Nothing to disable or confirm before enrollment starts.
	if rec, _, eb := doTotpSessionJSON(t, r, "DELETE", "/v1/me/totp", `{"code":"123456"}`, cookie, csrf); rec.Code != http.StatusConflict || eb.Error.Code != "totp_not_enabled" {
		t.Fatalf("disable before enroll: %d %s", rec.Code, eb.Error.Code)
	}
	if rec, _, eb := doTotpSessionJSON(t, r, "POST", "/v1/me/totp/confirm", `{"code":"123456"}`, cookie, csrf); rec.Code != http.StatusConflict || eb.Error.Code != "totp_not_enrolling" {
		t.Fatalf("confirm before enroll: %d %s", rec.Code, eb.Error.Code)
	}

	// Enrollment is a mutating session call: the CSRF header is required.
	if rec, _, eb := doTotpSessionJSON(t, r, "POST", "/v1/me/totp", "", cookie, ""); rec.Code != http.StatusForbidden || eb.Error.Code != "invalid_csrf" {
		t.Fatalf("enroll without CSRF: %d %s", rec.Code, eb.Error.Code)
	}

	rec, enrolled, _ := doTotpSessionJSON(t, r, "POST", "/v1/me/totp", "", cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("enroll: %d %s", rec.Code, rec.Body)
	}
	secretText, _ := enrolled["secret"].(string)
	raw, err := totpEncoding.DecodeString(secretText)
	if err != nil || len(raw) != totpSecretLen {
		t.Fatalf("enroll secret %q: %v", secretText, err)
	}
	if urlText, _ := enrolled["otpauth_url"].(string); !strings.Contains(urlText, "otpauth://totp/herald:sam@example.com?secret="+secretText) {
		t.Fatalf("otpauth_url: %q", urlText)
	}
	goodCode := currentTotpCode(raw, totpStepAt(time.Now()))

	if rec, _, eb := doTotpSessionJSON(t, r, "POST", "/v1/me/totp/confirm", fmt.Sprintf(`{"code":%q}`, wrongCode(raw)), cookie, csrf); rec.Code != http.StatusBadRequest || eb.Error.Code != "invalid_totp_code" {
		t.Fatalf("confirm wrong code: %d %s", rec.Code, eb.Error.Code)
	}
	rec, confirmed, _ := doTotpSessionJSON(t, r, "POST", "/v1/me/totp/confirm", fmt.Sprintf(`{"code":%q}`, goodCode), cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body)
	}
	recovery, _ := confirmed["recovery_codes"].([]any)
	if len(recovery) != recoveryCount {
		t.Fatalf("recovery codes: %v", confirmed)
	}
	recoveryCode := func(i int) string { s, _ := recovery[i].(string); return s }

	if rec, me, _ := doSession(t, r, "GET", "/v1/me", cookie, csrf, nil); rec.Code != http.StatusOK || me["user"].(map[string]any)["totp_enabled"] != true {
		t.Fatalf("me after confirm: %d %s", rec.Code, rec.Body)
	}
	if rec, _, eb := doTotpSessionJSON(t, r, "POST", "/v1/me/totp", "", cookie, csrf); rec.Code != http.StatusConflict || eb.Error.Code != "totp_enabled" {
		t.Fatalf("re-enroll while enabled: %d %s", rec.Code, eb.Error.Code)
	}

	// Login now demands a code: missing and wrong both fail as the same
	// invalid_credentials a wrong password gets.
	if rec, eb := loginWith(""); rec.Code != http.StatusUnauthorized || eb.Error.Code != "invalid_credentials" {
		t.Fatalf("login without code: %d %s", rec.Code, eb.Error.Code)
	}
	if rec, eb := loginWith(wrongCode(raw)); rec.Code != http.StatusUnauthorized || eb.Error.Code != "invalid_credentials" {
		t.Fatalf("login wrong code: %d %s", rec.Code, eb.Error.Code)
	}
	// The code consumed to confirm enrollment cannot be replayed at login.
	if rec, eb := loginWith(goodCode); rec.Code != http.StatusUnauthorized || eb.Error.Code != "invalid_credentials" {
		t.Fatalf("login with enrollment code: %d %s", rec.Code, eb.Error.Code)
	}
	// The next time step's code logs in once, then cannot be replayed.
	nextCode := currentTotpCode(raw, totpStepAt(time.Now())+1)
	if rec, eb := loginWith(nextCode); rec.Code != http.StatusOK {
		t.Fatalf("login good code: %d %s", rec.Code, eb.Error.Code)
	}
	if rec, eb := loginWith(nextCode); rec.Code != http.StatusUnauthorized || eb.Error.Code != "invalid_credentials" {
		t.Fatalf("login replayed code: %d %s", rec.Code, eb.Error.Code)
	}
	// A recovery code logs in once, then is spent.
	if rec, eb := loginWith(recoveryCode(0)); rec.Code != http.StatusOK {
		t.Fatalf("login recovery code: %d %s", rec.Code, eb.Error.Code)
	}
	if rec, eb := loginWith(recoveryCode(0)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("login spent recovery code: %d %s", rec.Code, eb.Error.Code)
	}

	// Regenerating recovery codes needs a valid code and retires the old set.
	if rec, _, eb := doTotpSessionJSON(t, r, "POST", "/v1/me/totp/recovery-codes", `{"code":"nope"}`, cookie, csrf); rec.Code != http.StatusBadRequest || eb.Error.Code != "invalid_totp_code" {
		t.Fatalf("regen bad code: %d %s", rec.Code, eb.Error.Code)
	}
	rec, regenerated, _ := doTotpSessionJSON(t, r, "POST", "/v1/me/totp/recovery-codes", fmt.Sprintf(`{"code":%q}`, recoveryCode(1)), cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("regen: %d %s", rec.Code, rec.Body)
	}
	newRecovery, _ := regenerated["recovery_codes"].([]any)
	if len(newRecovery) != recoveryCount {
		t.Fatalf("regen codes: %v", regenerated)
	}
	if rec, eb := loginWith(recoveryCode(2)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("login retired recovery code: %d %s", rec.Code, eb.Error.Code)
	}

	// Disabling needs a valid code too, then plain password login works.
	if rec, _, eb := doTotpSessionJSON(t, r, "DELETE", "/v1/me/totp", `{"code":"nope"}`, cookie, csrf); rec.Code != http.StatusBadRequest || eb.Error.Code != "invalid_totp_code" {
		t.Fatalf("disable bad code: %d %s", rec.Code, eb.Error.Code)
	}
	newFirst, _ := newRecovery[0].(string)
	if rec, _, _ := doTotpSessionJSON(t, r, "DELETE", "/v1/me/totp", fmt.Sprintf(`{"code":%q}`, newFirst), cookie, csrf); rec.Code != http.StatusNoContent {
		t.Fatalf("disable: %d %s", rec.Code, rec.Body)
	}
	if rec, eb := loginWith(""); rec.Code != http.StatusOK {
		t.Fatalf("login after disable: %d %s", rec.Code, eb.Error.Code)
	}
	if rec, me, _ := doSession(t, r, "GET", "/v1/me", cookie, csrf, nil); rec.Code != http.StatusOK || me["user"].(map[string]any)["totp_enabled"] != false {
		t.Fatalf("me after disable: %d %s", rec.Code, rec.Body)
	}
}

func TestTotpLifecycleRevokesOtherSessionsAndAudits(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	r := New(d)
	boot, _, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	cookie1, csrf1 := sessionCookie(t, boot), csrfCookie(t, boot)

	login := func(code string) (string, string) {
		t.Helper()
		body := testLoginBody
		if code != "" {
			body = fmt.Sprintf(`{"email":"sam@example.com","password":"correct horse battery","totp_code":%q}`, code)
		}
		rec, _, eb := doJSON(t, r, "POST", "/v1/auth/login", body, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("login code=%q: %d %s", code, rec.Code, eb.Error.Code)
		}
		return sessionCookie(t, rec), csrfCookie(t, rec)
	}
	live := func(cookie string) bool {
		t.Helper()
		rec, _, _ := doSession(t, r, "GET", "/v1/me", cookie, "", nil)
		return rec.Code == http.StatusOK
	}
	auditCount := func(action string) (int, string) {
		t.Helper()
		var n int
		var revoked string
		if err := pool.QueryRow(context.Background(), `
			SELECT count(*), coalesce(max(details->>'revoked_sessions'), '')
			FROM audit_records WHERE action = $1 AND resource_id = (SELECT id FROM users WHERE email = 'sam@example.com')`, action).Scan(&n, &revoked); err != nil {
			t.Fatal(err)
		}
		return n, revoked
	}

	// Two pre-existing sessions before TOTP enrollment.
	cookie2, _ := login("")
	cookie3, _ := login("")

	rec, enrolled, _ := doTotpSessionJSON(t, r, "POST", "/v1/me/totp", "", cookie1, csrf1)
	if rec.Code != http.StatusOK {
		t.Fatalf("enroll: %d %s", rec.Code, rec.Body)
	}
	secretText, _ := enrolled["secret"].(string)
	raw, err := totpEncoding.DecodeString(secretText)
	if err != nil {
		t.Fatal(err)
	}
	goodCode := currentTotpCode(raw, totpStepAt(time.Now()))
	rec, confirmed, _ := doTotpSessionJSON(t, r, "POST", "/v1/me/totp/confirm", fmt.Sprintf(`{"code":%q}`, goodCode), cookie1, csrf1)
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body)
	}
	for _, old := range []string{cookie2, cookie3} {
		if live(old) {
			t.Fatal("pre-existing session survived TOTP enrollment confirmation")
		}
	}
	if !live(cookie1) {
		t.Fatal("current session was revoked by TOTP confirmation")
	}
	if n, revoked := auditCount("auth.totp.enabled"); n != 1 || revoked != "2" {
		t.Fatalf("auth.totp.enabled audit records=%d revoked=%q, want 1/2", n, revoked)
	}

	recovery, _ := confirmed["recovery_codes"].([]any)
	codeAt := func(list []any, i int) string { s, _ := list[i].(string); return s }

	// Recovery-code rotation revokes sessions created after enrollment.
	cookie2, _ = login(codeAt(recovery, 0))
	cookie3, _ = login(codeAt(recovery, 1))
	rec, rotated, _ := doTotpSessionJSON(t, r, "POST", "/v1/me/totp/recovery-codes", fmt.Sprintf(`{"code":%q}`, codeAt(recovery, 2)), cookie1, csrf1)
	if rec.Code != http.StatusOK {
		t.Fatalf("regen: %d %s", rec.Code, rec.Body)
	}
	for _, old := range []string{cookie2, cookie3} {
		if live(old) {
			t.Fatal("pre-existing session survived recovery-code rotation")
		}
	}
	if !live(cookie1) {
		t.Fatal("current session was revoked by recovery-code rotation")
	}
	if n, revoked := auditCount("auth.totp.recovery_codes_regenerated"); n != 1 || revoked != "2" {
		t.Fatalf("auth.totp.recovery_codes_regenerated audit records=%d revoked=%q, want 1/2", n, revoked)
	}

	// Disabling revokes sessions created after rotation.
	newRecovery, _ := rotated["recovery_codes"].([]any)
	cookie2, _ = login(codeAt(newRecovery, 0))
	cookie3, _ = login(codeAt(newRecovery, 1))
	rec, _, eb := doTotpSessionJSON(t, r, "DELETE", "/v1/me/totp", fmt.Sprintf(`{"code":%q}`, codeAt(newRecovery, 2)), cookie1, csrf1)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("disable: %d %s", rec.Code, eb.Error.Code)
	}
	for _, old := range []string{cookie2, cookie3} {
		if live(old) {
			t.Fatal("pre-existing session survived TOTP disable")
		}
	}
	if !live(cookie1) {
		t.Fatal("current session was revoked by TOTP disable")
	}
	if n, revoked := auditCount("auth.totp.disabled"); n != 1 || revoked != "2" {
		t.Fatalf("auth.totp.disabled audit records=%d revoked=%q, want 1/2", n, revoked)
	}
}
