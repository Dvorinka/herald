package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Dvorinka/herald/internal/testdb"
)

func sessionIDs(t *testing.T, body map[string]any) []string {
	t.Helper()
	raw, _ := body["sessions"].([]any)
	ids := make([]string, 0, len(raw))
	for _, item := range raw {
		row, _ := item.(map[string]any)
		id, _ := row["id"].(string)
		ids = append(ids, id)
	}
	return ids
}

// TestSessionProvenance: a session records the TCP peer and User-Agent of
// the sign-in that created it. An unparseable peer and a missing header
// record nulls, and a long agent header is truncated to the contract cap.
func TestSessionProvenance(t *testing.T) {
	r := New(deps(testdb.New(t)))
	boot, _, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	_ = boot

	loginRaw := func(remoteAddr, ua string) string {
		req := httptest.NewRequest("POST", "/v1/auth/login", strings.NewReader(testLoginBody))
		req.Header.Set("Content-Type", "application/json")
		if ua != "" {
			req.Header.Set("User-Agent", ua)
		}
		req.RemoteAddr = remoteAddr
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("login from %q: %d %s", remoteAddr, rec.Code, rec.Body)
		}
		return sessionCookie(t, rec)
	}
	withIP := loginRaw("198.51.100.7:443", "SessionProbe/1.0")
	bare := loginRaw("bogus", "")
	longAgent := loginRaw("[2001:db8::7]:443", strings.Repeat("u", 600))

	currentRow := func(cookie string) map[string]any {
		t.Helper()
		rec, listed, _ := doSessionJSON(t, r, "GET", "/v1/me/sessions", cookie, "", "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("list sessions: %d %s", rec.Code, rec.Body)
		}
		for _, item := range listed["sessions"].([]any) {
			row := item.(map[string]any)
			if row["current"] == true {
				return row
			}
		}
		t.Fatalf("no current session in %v", listed)
		return nil
	}

	row := currentRow(withIP)
	if row["ip_address"] != "198.51.100.7" || row["user_agent"] != "SessionProbe/1.0" {
		t.Fatalf("provenance row = ip %v ua %v, want 198.51.100.7 / SessionProbe/1.0", row["ip_address"], row["user_agent"])
	}
	row = currentRow(bare)
	for _, key := range []string{"ip_address", "user_agent"} {
		v, ok := row[key]
		if !ok || v != nil {
			t.Fatalf("bare %s = %v (present %v), want explicit null", key, v, ok)
		}
	}
	row = currentRow(longAgent)
	if row["ip_address"] != "2001:db8::7" {
		t.Fatalf("ipv6 provenance ip = %v, want 2001:db8::7", row["ip_address"])
	}
	if ua, _ := row["user_agent"].(string); utf8.RuneCountInString(ua) != 512 {
		t.Fatalf("long user agent stored as %d runes, want 512", utf8.RuneCountInString(ua))
	}
}

func TestAccountSessionsAndPassword(t *testing.T) {
	r := New(deps(testdb.New(t)))
	boot, _, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	cookie1, csrf1 := sessionCookie(t, boot), csrfCookie(t, boot)

	login := func(body string) (string, string, int) {
		rec, _, _ := doJSON(t, r, "POST", "/v1/auth/login", body, nil)
		return sessionCookie(t, rec), csrfCookie(t, rec), rec.Code
	}
	cookie2, _, code := login(testLoginBody)
	if code != http.StatusOK || cookie2 == "" {
		t.Fatalf("second login: %d", code)
	}
	cookie3, _, code := login(testLoginBody)
	if code != http.StatusOK || cookie3 == "" {
		t.Fatalf("third login: %d", code)
	}

	// Unauthenticated listing is refused.
	if rec, _, eb := doSessionJSON(t, r, "GET", "/v1/me/sessions", "", "", "", nil); rec.Code != http.StatusUnauthorized || eb.Error.Code != "unauthorized" {
		t.Fatalf("sessions without a session: %d %s", rec.Code, eb.Error.Code)
	}

	rec, listed, _ := doSessionJSON(t, r, "GET", "/v1/me/sessions", cookie1, csrf1, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list sessions: %d %s", rec.Code, rec.Body)
	}
	ids := sessionIDs(t, listed)
	if len(ids) != 3 {
		t.Fatalf("sessions = %v, want 3 live sessions", ids)
	}
	current := 0
	for _, item := range listed["sessions"].([]any) {
		row := item.(map[string]any)
		if !strings.HasPrefix(row["id"].(string), "ses_") {
			t.Fatalf("session id = %v, want a ses_ id", row["id"])
		}
		if row["current"] == true {
			current++
		}
	}
	if current != 1 {
		t.Fatalf("current sessions = %d, want exactly 1", current)
	}

	// Unknown ids are 404, and revoking needs the CSRF header.
	if rec, _, eb := doSessionJSON(t, r, "DELETE", "/v1/me/sessions/ses_nope", cookie1, "", "", nil); rec.Code != http.StatusForbidden || eb.Error.Code != "invalid_csrf" {
		t.Fatalf("revoke without CSRF: %d %s", rec.Code, eb.Error.Code)
	}
	if rec, _, eb := doSessionJSON(t, r, "DELETE", "/v1/me/sessions/ses_nope", cookie1, csrf1, "", nil); rec.Code != http.StatusNotFound || eb.Error.Code != "not_found" {
		t.Fatalf("revoke unknown session: %d %s", rec.Code, eb.Error.Code)
	}

	// Revoke the second session by id; its cookies stop working. Its id is
	// the one that lists itself as current.
	_, asSecond, _ := doSessionJSON(t, r, "GET", "/v1/me/sessions", cookie2, "", "", nil)
	other := ""
	for _, item := range asSecond["sessions"].([]any) {
		row := item.(map[string]any)
		if row["current"] == true {
			other = row["id"].(string)
			break
		}
	}
	if other == "" {
		t.Fatalf("second session does not list itself current: %v", asSecond)
	}
	if rec, _, eb := doSessionJSON(t, r, "DELETE", "/v1/me/sessions/"+other, cookie1, csrf1, "", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke other session: %d %s", rec.Code, eb.Error.Code)
	}
	if rec, _, _ := doSessionJSON(t, r, "GET", "/v1/me", cookie2, "", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked session still authenticates: %d", rec.Code)
	}
	_, listed, _ = doSessionJSON(t, r, "GET", "/v1/me/sessions", cookie1, csrf1, "", nil)
	if ids := sessionIDs(t, listed); len(ids) != 2 {
		t.Fatalf("sessions after one revoke = %v, want 2", ids)
	}

	// Revoke-others needs CSRF, then revokes the remaining other session.
	if rec, _, eb := doSessionJSON(t, r, "POST", "/v1/me/sessions/revoke-others", cookie1, "", "", nil); rec.Code != http.StatusForbidden || eb.Error.Code != "invalid_csrf" {
		t.Fatalf("revoke-others without CSRF: %d %s", rec.Code, eb.Error.Code)
	}
	rec, out, _ := doSessionJSON(t, r, "POST", "/v1/me/sessions/revoke-others", cookie1, csrf1, "", nil)
	if rec.Code != http.StatusOK || out["revoked"] != float64(1) {
		t.Fatalf("revoke-others: %d %v", rec.Code, out)
	}
	if rec, _, _ := doSessionJSON(t, r, "GET", "/v1/me", cookie3, "", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("third session survived revoke-others: %d", rec.Code)
	}

	// Password change: CSRF, current password, and length are all enforced.
	cookie4, _, code := login(testLoginBody)
	if code != http.StatusOK {
		t.Fatalf("fourth login: %d", code)
	}
	change := func(current, next, csrf string) (int, errorBody) {
		body := fmt.Sprintf(`{"current_password":%q,"new_password":%q}`, current, next)
		rec, _, eb := doSessionJSON(t, r, "PUT", "/v1/me/password", cookie1, csrf, body, nil)
		return rec.Code, eb
	}
	if code, eb := change("correct horse battery", "a brand new password", ""); code != http.StatusForbidden || eb.Error.Code != "invalid_csrf" {
		t.Fatalf("change without CSRF: %d %s", code, eb.Error.Code)
	}
	if code, eb := change("not the password", "a brand new password", csrf1); code != http.StatusUnauthorized || eb.Error.Code != "invalid_current_password" {
		t.Fatalf("change with wrong current: %d %s", code, eb.Error.Code)
	}
	if code, eb := change("correct horse battery", "short", csrf1); code != http.StatusBadRequest || eb.Error.Code != "invalid_request" {
		t.Fatalf("change with short new password: %d %s", code, eb.Error.Code)
	}
	if code, eb := change("correct horse battery", "a brand new password", csrf1); code != http.StatusNoContent {
		t.Fatalf("change password: %d %s", code, eb.Error.Code)
	}
	// Other sessions were revoked by the change; this one still works.
	if rec, _, _ := doSessionJSON(t, r, "GET", "/v1/me", cookie4, "", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("session survived password change: %d", rec.Code)
	}
	if rec, _, _ := doSessionJSON(t, r, "GET", "/v1/me", cookie1, "", "", nil); rec.Code != http.StatusOK {
		t.Fatalf("current session died on password change: %d", rec.Code)
	}
	if _, _, code := login(testLoginBody); code != http.StatusUnauthorized {
		t.Fatalf("old password still signs in: %d", code)
	}
	if _, _, code := login(`{"email":"sam@example.com","password":"a brand new password"}`); code != http.StatusOK {
		t.Fatalf("new password does not sign in: %d", code)
	}

	// Revoking the current session clears it, like logout.
	_, listed, _ = doSessionJSON(t, r, "GET", "/v1/me/sessions", cookie1, csrf1, "", nil)
	for _, item := range listed["sessions"].([]any) {
		row := item.(map[string]any)
		if row["current"] == true {
			if rec, _, eb := doSessionJSON(t, r, "DELETE", "/v1/me/sessions/"+row["id"].(string), cookie1, csrf1, "", nil); rec.Code != http.StatusNoContent {
				t.Fatalf("revoke current session: %d %s", rec.Code, eb.Error.Code)
			}
		}
	}
	if rec, _, _ := doSessionJSON(t, r, "GET", "/v1/me", cookie1, "", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("current session survived its own revoke: %d", rec.Code)
	}
}
