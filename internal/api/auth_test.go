package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func doJSON(t *testing.T, h http.Handler, method, path, body string, header map[string]string) (*httptest.ResponseRecorder, map[string]any, errorBody) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("X-Request-Id") == "" {
		t.Fatalf("%s %s: %d without X-Request-Id", method, path, rec.Code)
	}
	var out map[string]any
	if rec.Code < 400 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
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

func cookieNamed(t *testing.T, rec *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func sessionCookie(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if c := cookieNamed(t, rec, "herald_session"); c != nil {
		return c.Value
	}
	return ""
}

func csrfCookie(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if c := cookieNamed(t, rec, "herald_csrf"); c != nil {
		return c.Value
	}
	return ""
}

// doSession sends a request with the given session and CSRF cookie values.
// Pass csrf "" to simulate a client that never got the CSRF cookie.
func doSession(t *testing.T, h http.Handler, method, path, session, csrf string, header map[string]string) (*httptest.ResponseRecorder, map[string]any, errorBody) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if session != "" {
		req.AddCookie(&http.Cookie{Name: "herald_session", Value: session})
	}
	if csrf != "" {
		req.AddCookie(&http.Cookie{Name: "herald_csrf", Value: csrf})
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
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

const (
	testBootstrapBody = `{"name":"Sam Ortiz","email":"Sam@Example.com","password":"correct horse battery"}`
	testLoginBody     = `{"email":"sam@example.com","password":"correct horse battery"}`
)

func TestBootstrapLoginMeLogout(t *testing.T) {
	pool := testdb.New(t)
	r := New(deps(pool))

	boot, me, eb := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	if boot.Code != http.StatusCreated || eb.Error.Code != "" {
		t.Fatalf("bootstrap: %d %s", boot.Code, boot.Body)
	}
	cookie := sessionCookie(t, boot)
	csrf := csrfCookie(t, boot)
	if cookie == "" || csrf == "" {
		t.Fatalf("bootstrap cookies: session %q csrf %q", cookie, csrf)
	}
	if cookieNamed(t, boot, "herald_session").Secure || cookieNamed(t, boot, "herald_csrf").Secure {
		t.Fatal("plain-HTTP bootstrap unexpectedly marked cookies Secure")
	}
	user, _ := me["user"].(map[string]any)
	if user["email"] != "sam@example.com" {
		t.Fatalf("bootstrap user: %v", user)
	}
	projects, _ := me["projects"].([]any)
	if len(projects) != 1 {
		t.Fatalf("bootstrap projects: %v", me["projects"])
	}
	personal, _ := projects[0].(map[string]any)
	if personal["slug"] != "sam-ortiz" || personal["name"] != "Sam Ortiz's project" || personal["role"] != "owner" {
		t.Fatalf("bootstrap personal project: %v", personal)
	}
	var keys int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM api_keys WHERE project_id = $1`, personal["id"]).Scan(&keys); err != nil || keys != 0 {
		t.Fatalf("personal project api keys=%d err=%v, want 0", keys, err)
	}

	if rec, got, _ := doSession(t, r, "GET", "/v1/me", cookie, csrf, nil); rec.Code != http.StatusOK || got["user"].(map[string]any)["id"] != user["id"] {
		t.Fatalf("me after bootstrap: %d %s", rec.Code, rec.Body)
	}

	login, me2, eb := doJSON(t, r, "POST", "/v1/auth/login", testLoginBody, nil)
	if login.Code != http.StatusOK || eb.Error.Code != "" {
		t.Fatalf("login: %d %s", login.Code, login.Body)
	}
	loginCookie := sessionCookie(t, login)
	loginCSRF := csrfCookie(t, login)
	if loginCookie == "" || loginCookie == cookie || loginCSRF == "" || loginCSRF == csrf {
		t.Fatalf("login cookies: session %q csrf %q", loginCookie, loginCSRF)
	}
	if me2["user"].(map[string]any)["id"] != user["id"] {
		t.Fatalf("login me: %v", me2["user"])
	}

	if rec, _, eb := doJSON(t, r, "POST", "/v1/auth/login", `{"email":"sam@example.com","password":"wrong password here"}`, nil); rec.Code != http.StatusUnauthorized || eb.Error.Code != "invalid_credentials" {
		t.Fatalf("bad login: %d %s", rec.Code, rec.Body)
	}
	if rec, _, eb := doJSON(t, r, "POST", "/v1/auth/bootstrap", `{"name":"Other","email":"other@example.com","password":"another long password"}`, nil); rec.Code != http.StatusConflict || eb.Error.Code != "bootstrap_complete" {
		t.Fatalf("second bootstrap: %d %s", rec.Code, rec.Body)
	}

	// Logout is a mutating session call: no CSRF header, then a wrong one,
	// then the right one.
	if rec, _, eb := doSession(t, r, "POST", "/v1/auth/logout", loginCookie, loginCSRF, nil); rec.Code != http.StatusForbidden || eb.Error.Code != "invalid_csrf" {
		t.Fatalf("logout without CSRF header: %d %s", rec.Code, rec.Body)
	}
	if rec, _, eb := doSession(t, r, "POST", "/v1/auth/logout", loginCookie, loginCSRF, map[string]string{"X-Herald-CSRF": "not-the-token"}); rec.Code != http.StatusForbidden || eb.Error.Code != "invalid_csrf" {
		t.Fatalf("logout with wrong CSRF: %d %s", rec.Code, rec.Body)
	}
	if rec, _, eb := doSession(t, r, "POST", "/v1/auth/logout", loginCookie, loginCSRF, map[string]string{"X-Herald-CSRF": loginCSRF}); rec.Code != http.StatusNoContent || eb.Error.Code != "" {
		t.Fatalf("logout: %d %s", rec.Code, rec.Body)
	}
	if rec, _, eb := doSession(t, r, "GET", "/v1/me", loginCookie, loginCSRF, nil); rec.Code != http.StatusUnauthorized || eb.Error.Code != "unauthorized" {
		t.Fatalf("me after logout: %d %s", rec.Code, rec.Body)
	}
}

func TestSecureCookiesBehindHTTPSProxy(t *testing.T) {
	d := deps(testdb.New(t))
	d.SecureCookies = true
	r := New(d)

	boot, _, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	if boot.Code != http.StatusCreated {
		t.Fatalf("bootstrap: %d %s", boot.Code, boot.Body)
	}
	for _, name := range []string{"herald_session", "herald_csrf"} {
		c := cookieNamed(t, boot, name)
		if c == nil || !c.Secure {
			t.Fatalf("bootstrap cookie %s is not Secure: %#v", name, c)
		}
	}

	cookie, csrf := sessionCookie(t, boot), csrfCookie(t, boot)
	logout, _, _ := doSession(t, r, "POST", "/v1/auth/logout", cookie, csrf, map[string]string{"X-Herald-CSRF": csrf})
	if logout.Code != http.StatusNoContent {
		t.Fatalf("logout: %d %s", logout.Code, logout.Body)
	}
	for _, name := range []string{"herald_session", "herald_csrf"} {
		c := cookieNamed(t, logout, name)
		if c == nil || !c.Secure {
			t.Fatalf("logout clearing cookie %s is not Secure: %#v", name, c)
		}
	}
}

func TestMeBootstrapRequired(t *testing.T) {
	r := New(deps(testdb.New(t)))

	// No users yet: first-run UI must offer bootstrap, not login.
	if rec, _, eb := doSession(t, r, "GET", "/v1/me", "", "", nil); rec.Code != http.StatusUnauthorized || eb.Error.Code != "bootstrap_required" {
		t.Fatalf("me on empty instance: %d %s", rec.Code, rec.Body)
	}
	if rec, _, eb := doSession(t, r, "GET", "/v1/me", "forged", "", nil); rec.Code != http.StatusUnauthorized || eb.Error.Code != "bootstrap_required" {
		t.Fatalf("me with forged cookie on empty instance: %d %s", rec.Code, rec.Body)
	}

	boot, _, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	if boot.Code != http.StatusCreated {
		t.Fatalf("bootstrap: %d %s", boot.Code, boot.Body)
	}
	// Users exist now: a missing session is the ordinary unauthorized.
	if rec, _, eb := doSession(t, r, "GET", "/v1/me", "", "", nil); rec.Code != http.StatusUnauthorized || eb.Error.Code != "unauthorized" {
		t.Fatalf("me after bootstrap without session: %d %s", rec.Code, rec.Body)
	}
}

func TestBootstrapWithProjectsNeedsAdminKey(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	r := New(d)
	ctx := context.Background()

	// A v0.1 deployment: a project and its admin key exist, but no users.
	proj, _, adminKey, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, readerKey, err := d.Store.CreateAPIKey(ctx, proj.ID, "reader", []apikey.Scope{apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	_, projectAdminKey, err := d.Store.CreateAPIKey(ctx, proj.ID, "project admin", []apikey.Scope{apikey.ProjectsAdmin}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}

	if rec, _, eb := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil); rec.Code != http.StatusUnauthorized || eb.Error.Code != "unauthorized" {
		t.Fatalf("bootstrap without key: %d %s", rec.Code, rec.Body)
	}
	if rec, _, eb := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, map[string]string{"Authorization": "Bearer hk_live_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}); rec.Code != http.StatusUnauthorized || eb.Error.Code != "unauthorized" {
		t.Fatalf("bootstrap with unknown key: %d %s", rec.Code, rec.Body)
	}
	if rec, _, eb := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, map[string]string{"Authorization": "Bearer " + readerKey}); rec.Code != http.StatusForbidden || eb.Error.Code != "forbidden" {
		t.Fatalf("bootstrap with non-admin key: %d %s", rec.Code, rec.Body)
	}
	// Project lifecycle administration is intentionally narrower than the
	// bootstrap trust decision: only the legacy full-admin bundle may create
	// the first dashboard owner of an existing project.
	if rec, _, eb := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, map[string]string{"Authorization": "Bearer " + projectAdminKey}); rec.Code != http.StatusForbidden || eb.Error.Code != "forbidden" {
		t.Fatalf("bootstrap with projects-only admin key: %d %s", rec.Code, rec.Body)
	}

	boot, me, eb := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, map[string]string{"Authorization": "Bearer " + adminKey})
	if boot.Code != http.StatusCreated || eb.Error.Code != "" {
		t.Fatalf("bootstrap with admin key: %d %s", boot.Code, boot.Body)
	}
	projects, _ := me["projects"].([]any)
	if len(projects) != 1 {
		t.Fatalf("bootstrap projects: %v", me["projects"])
	}
	p0, _ := projects[0].(map[string]any)
	if p0["slug"] != "acme" || p0["role"] != "owner" {
		t.Fatalf("bootstrap membership: %v", p0)
	}
}

func TestBootstrapTokenEnforced(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	r := New(d)
	orig := bootstrapTokenEnv
	bootstrapTokenEnv = func() string { return "test-bootstrap-token" }
	t.Cleanup(func() { bootstrapTokenEnv = orig })

	for _, header := range []map[string]string{nil, {"X-Herald-Bootstrap-Token": "wrong"}} {
		if rec, _, eb := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, header); rec.Code != http.StatusForbidden || eb.Error.Code != "invalid_bootstrap_token" {
			t.Fatalf("bootstrap with %v: %d %s, want 403 invalid_bootstrap_token", header, rec.Code, rec.Body)
		}
	}
	has, err := d.Store.HasUsers(context.Background())
	if err != nil || has {
		t.Fatalf("rejected bootstrap created a user: has=%v err=%v", has, err)
	}
	if rec, _, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, map[string]string{"X-Herald-Bootstrap-Token": "test-bootstrap-token"}); rec.Code != http.StatusCreated {
		t.Fatalf("bootstrap with token: %d %s, want 201", rec.Code, rec.Body)
	}
}

func TestLoginPreBindThrottleRejectsMalformedJSON(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	r := New(d)
	ctx := context.Background()
	// Exhaust the IP budget directly (httptest clients are 192.0.2.1) so
	// the next attempt must be refused before JSON parsing.
	for i := 0; i < loginIPLimit; i++ {
		ok, _, err := d.Store.AllowAttempt(ctx, "ip:192.0.2.1", loginIPLimit, loginPeriod)
		if err != nil || !ok {
			t.Fatalf("seed attempt %d: ok=%v err=%v", i+1, ok, err)
		}
	}
	rec, _, eb := doJSON(t, r, "POST", "/v1/auth/login", `{not json`, nil)
	if rec.Code != http.StatusTooManyRequests || eb.Error.Code != "rate_limited" {
		t.Fatalf("throttled malformed login: %d %s, want 429 rate_limited (pre-bind), not 400", rec.Code, rec.Body)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("429 without Retry-After")
	}
}

func TestCheckSecurityPosture(t *testing.T) {
	contains := func(list []string, sub string) bool {
		for _, s := range list {
			if strings.Contains(s, sub) {
				return true
			}
		}
		return false
	}
	if w := CheckSecurityPosture("https://herald.example.com", false, []string{"10.0.0.1"}); !contains(w, "Secure cookies") {
		t.Fatalf("https without secure cookies: %v", w)
	}
	if w := CheckSecurityPosture("https://herald.example.com", true, []string{"0.0.0.0/0"}); !contains(w, "trust-all") {
		t.Fatalf("trust-all v4: %v", w)
	}
	if w := CheckSecurityPosture("https://herald.example.com", true, []string{"::/0"}); !contains(w, "trust-all") {
		t.Fatalf("trust-all v6: %v", w)
	}
	if w := CheckSecurityPosture("https://herald.example.com", true, nil); !contains(w, "trusted proxies") {
		t.Fatalf("https no proxies: %v", w)
	}
	if w := CheckSecurityPosture("https://herald.example.com", true, []string{"10.0.0.0/8"}); len(w) != 0 {
		t.Fatalf("healthy posture warned: %v", w)
	}
	if w := CheckSecurityPosture("http://localhost:8080", false, nil); len(w) != 0 {
		t.Fatalf("plain http local warned: %v", w)
	}
}

func TestLoginThrottled(t *testing.T) {
	r := New(deps(testdb.New(t)))
	body := `{"email":"nobody@example.com","password":"correct horse battery"}`
	for i := 0; i < loginEmailLimit; i++ {
		if rec, _, _ := doJSON(t, r, "POST", "/v1/auth/login", body, nil); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d %s", i+1, rec.Code, rec.Body)
		}
	}
	rec, _, eb := doJSON(t, r, "POST", "/v1/auth/login", body, nil)
	if rec.Code != http.StatusTooManyRequests || eb.Error.Code != "rate_limited" {
		t.Fatalf("attempt %d: %d %s", loginEmailLimit+1, rec.Code, rec.Body)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("429 without Retry-After")
	}
}

func TestSessionCSRFOnProjectRoutes(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	r := New(d)
	ctx := context.Background()

	boot, _, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	cookie, csrf := sessionCookie(t, boot), csrfCookie(t, boot)
	u, err := d.Store.UserByEmail(ctx, "sam@example.com")
	if err != nil {
		t.Fatal(err)
	}
	acme, _, _, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.AddMembership(ctx, acme.ID, u.ID, "owner"); err != nil {
		t.Fatal(err)
	}

	// A mutating project call without the CSRF header is refused before the
	// handler runs; the same call with it reaches validation instead.
	if rec, _, eb := doSession(t, r, "POST", "/v1/emails", cookie, csrf, map[string]string{"Herald-Project": "acme"}); rec.Code != http.StatusForbidden || eb.Error.Code != "invalid_csrf" {
		t.Fatalf("session POST without CSRF: %d %s", rec.Code, rec.Body)
	}
	req := httptest.NewRequest("POST", "/v1/emails", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "herald_session", Value: cookie})
	req.AddCookie(&http.Cookie{Name: "herald_csrf", Value: csrf})
	req.Header.Set("X-Herald-CSRF", csrf)
	req.Header.Set("Herald-Project", "acme")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code == http.StatusForbidden {
		t.Fatalf("session POST with CSRF still refused: %d %s", rec.Code, rec.Body)
	}
}

func TestSessionProjectAccess(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	r := New(d)
	ctx := context.Background()

	boot, _, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	cookie, csrf := sessionCookie(t, boot), csrfCookie(t, boot)
	u, err := d.Store.UserByEmail(ctx, "sam@example.com")
	if err != nil {
		t.Fatal(err)
	}
	acme, _, _, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	globex, _, _, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.AddMembership(ctx, acme.ID, u.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if err := d.Store.AddMembership(ctx, globex.ID, u.ID, "viewer"); err != nil {
		t.Fatal(err)
	}

	if rec, _, eb := doSession(t, r, "GET", "/v1/api-keys", cookie, csrf, nil); rec.Code != http.StatusBadRequest || eb.Error.Code != "project_required" {
		t.Fatalf("no project header with two memberships: %d %s", rec.Code, rec.Body)
	}
	if rec, _, eb := doSession(t, r, "GET", "/v1/api-keys", cookie, csrf, map[string]string{"Herald-Project": "acme"}); rec.Code != http.StatusOK {
		t.Fatalf("owner api-keys: %d %s", rec.Code, rec.Body)
	} else if eb.Error.Code != "" {
		t.Fatalf("owner api-keys error: %s", eb.Error.Code)
	}
	if rec, _, eb := doSession(t, r, "GET", "/v1/api-keys", cookie, csrf, map[string]string{"Herald-Project": "globex"}); rec.Code != http.StatusForbidden || eb.Error.Code != "forbidden" {
		t.Fatalf("viewer api-keys: %d %s", rec.Code, rec.Body)
	}
	if rec, _, eb := doSession(t, r, "GET", "/v1/emails", cookie, csrf, map[string]string{"Herald-Project": "globex"}); rec.Code != http.StatusOK {
		t.Fatalf("viewer emails: %d %s", rec.Code, rec.Body)
	} else if eb.Error.Code != "" {
		t.Fatalf("viewer emails error: %s", eb.Error.Code)
	}
	if rec, _, eb := doSession(t, r, "GET", "/v1/emails", cookie, csrf, map[string]string{"Herald-Project": "nope"}); rec.Code != http.StatusNotFound || eb.Error.Code != "project_not_found" {
		t.Fatalf("foreign project: %d %s", rec.Code, rec.Body)
	}
}
