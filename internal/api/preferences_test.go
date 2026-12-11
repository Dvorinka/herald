package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

// doPreferencesJSON is doSession with a JSON body and an optional CSRF header
// value (pass "" to omit it, "csrf" to echo the cookie, anything else raw).
func doPreferencesJSON(t *testing.T, h http.Handler, method, path, session, csrf, csrfHeader, body string) (*httptest.ResponseRecorder, map[string]any, errorBody) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if session != "" {
		req.AddCookie(&http.Cookie{Name: "herald_session", Value: session})
	}
	if csrf != "" {
		req.AddCookie(&http.Cookie{Name: "herald_csrf", Value: csrf})
	}
	if csrfHeader == "csrf" {
		req.Header.Set("X-Herald-CSRF", csrf)
	} else if csrfHeader != "" {
		req.Header.Set("X-Herald-CSRF", csrfHeader)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	if rec.Code < 400 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s: decode: %v (%s)", method, path, err, rec.Body)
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

func prefsOf(t *testing.T, body map[string]any) (string, string, string) {
	t.Helper()
	theme, _ := body["theme"].(string)
	density, _ := body["density"].(string)
	timezone, _ := body["timezone"].(string)
	return theme, density, timezone
}

func TestUserPreferences(t *testing.T) {
	r := New(deps(testdb.New(t)))

	boot, _, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	if boot.Code != http.StatusCreated {
		t.Fatalf("bootstrap: %d %s", boot.Code, boot.Body)
	}
	cookie := sessionCookie(t, boot)
	csrf := csrfCookie(t, boot)

	// Defaults before anything is set.
	rec, got, _ := doPreferencesJSON(t, r, "GET", "/v1/me/preferences", cookie, csrf, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get defaults: %d %s", rec.Code, rec.Body)
	}
	if theme, density, tz := prefsOf(t, got); theme != "system" || density != "comfortable" || tz != "" {
		t.Fatalf("defaults: got %q %q %q", theme, density, tz)
	}

	// PUT is a mutating session call: no CSRF header, then a wrong one.
	if rec, _, eb := doPreferencesJSON(t, r, "PUT", "/v1/me/preferences", cookie, csrf, "", `{"theme":"dark"}`); rec.Code != http.StatusForbidden || eb.Error.Code != "invalid_csrf" {
		t.Fatalf("put without csrf: %d %s", rec.Code, rec.Body)
	}
	if rec, _, eb := doPreferencesJSON(t, r, "PUT", "/v1/me/preferences", cookie, csrf, "not-the-token", `{"theme":"dark"}`); rec.Code != http.StatusForbidden || eb.Error.Code != "invalid_csrf" {
		t.Fatalf("put with wrong csrf: %d %s", rec.Code, rec.Body)
	}

	// Partial update merges: theme and timezone set, density stays default.
	rec, got, _ = doPreferencesJSON(t, r, "PUT", "/v1/me/preferences", cookie, csrf, "csrf", `{"theme":"dark","timezone":"Europe/Prague"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("put theme+timezone: %d %s", rec.Code, rec.Body)
	}
	if theme, density, tz := prefsOf(t, got); theme != "dark" || density != "comfortable" || tz != "Europe/Prague" {
		t.Fatalf("after put: got %q %q %q", theme, density, tz)
	}

	// A second partial update keeps the earlier fields.
	rec, got, _ = doPreferencesJSON(t, r, "PUT", "/v1/me/preferences", cookie, csrf, "csrf", `{"density":"compact"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("put density: %d %s", rec.Code, rec.Body)
	}
	if theme, density, tz := prefsOf(t, got); theme != "dark" || density != "compact" || tz != "Europe/Prague" {
		t.Fatalf("after density put: got %q %q %q", theme, density, tz)
	}

	// GET now returns the stored row.
	rec, got, _ = doPreferencesJSON(t, r, "GET", "/v1/me/preferences", cookie, csrf, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get stored: %d %s", rec.Code, rec.Body)
	}
	if theme, density, tz := prefsOf(t, got); theme != "dark" || density != "compact" || tz != "Europe/Prague" {
		t.Fatalf("stored: got %q %q %q", theme, density, tz)
	}

	// Empty timezone clears back to the browser zone.
	rec, got, _ = doPreferencesJSON(t, r, "PUT", "/v1/me/preferences", cookie, csrf, "csrf", `{"timezone":""}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("put clear timezone: %d %s", rec.Code, rec.Body)
	}
	if _, _, tz := prefsOf(t, got); tz != "" {
		t.Fatalf("timezone not cleared: %q", tz)
	}

	// Closed key set: bad values are 400 invalid_request and change nothing.
	for _, body := range []string{`{"theme":"purple"}`, `{"density":"cozy"}`, `{"timezone":"Mars/Olympus_Mons"}`} {
		if rec, _, eb := doPreferencesJSON(t, r, "PUT", "/v1/me/preferences", cookie, csrf, "csrf", body); rec.Code != http.StatusBadRequest || eb.Error.Code != "invalid_request" {
			t.Fatalf("put %s: %d %s", body, rec.Code, rec.Body)
		}
	}
	rec, got, _ = doPreferencesJSON(t, r, "GET", "/v1/me/preferences", cookie, csrf, "", "")
	if theme, density, tz := prefsOf(t, got); theme != "dark" || density != "compact" || tz != "" {
		t.Fatalf("after rejected puts: got %q %q %q", theme, density, tz)
	}

	// No session at all.
	if rec, _, eb := doPreferencesJSON(t, r, "GET", "/v1/me/preferences", "", "", "", ""); rec.Code != http.StatusUnauthorized || eb.Error.Code != "unauthorized" {
		t.Fatalf("get without session: %d %s", rec.Code, rec.Body)
	}
}

func TestUserPreferencesRejectAPIKey(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	for _, method := range []string{"GET", "PUT"} {
		var body any
		if method == "PUT" {
			body = map[string]any{"theme": "dark"}
		}
		rec := jsonRequest(t, r, method, "/v1/me/preferences", key, body, nil)
		var eb errorBody
		if err := json.Unmarshal(rec.Body.Bytes(), &eb); err != nil || rec.Code != http.StatusUnauthorized || eb.Error.Code != "unauthorized" {
			t.Fatalf("%s with api key: %d %s", method, rec.Code, rec.Body)
		}
	}
}
