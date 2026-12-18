package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/id"
	"github.com/Dvorinka/herald/internal/testdb"
)

// doSessionJSON is doSession with a JSON body and the CSRF header echoing
// the CSRF cookie, the way the dashboard calls mutating session routes.
// Pass csrf "" to send the session cookie without any CSRF pair.
func doSessionJSON(t *testing.T, h http.Handler, method, path, session, csrf, body string, header map[string]string) (*httptest.ResponseRecorder, map[string]any, errorBody) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if session != "" {
		req.AddCookie(&http.Cookie{Name: "herald_session", Value: session})
	}
	if csrf != "" {
		req.AddCookie(&http.Cookie{Name: "herald_csrf", Value: csrf})
		req.Header.Set("X-Herald-CSRF", csrf)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	if rec.Code < 400 && rec.Code != http.StatusNoContent {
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

// insertAccount seeds a user row directly, the way an invite accept or a
// bootstrap would have created it, and returns its id.
func insertAccount(t *testing.T, d Deps, name, email, password string) string {
	t.Helper()
	hash, err := hashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	uid := id.New("usr")
	if _, err := d.DB.Exec(context.Background(), `
		INSERT INTO users (id, name, email, password_hash) VALUES ($1, $2, $3, $4)`,
		uid, name, email, hash); err != nil {
		t.Fatal(err)
	}
	return uid
}

func loginCookies(t *testing.T, h http.Handler, email, password string) (session, csrf, userID string) {
	t.Helper()
	body := fmt.Sprintf(`{"email":%q,"password":%q}`, email, password)
	rec, me, _ := doJSON(t, h, "POST", "/v1/auth/login", body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("login %s: %d %s", email, rec.Code, rec.Body)
	}
	if u, ok := me["user"].(map[string]any); ok {
		userID, _ = u["id"].(string)
	}
	return sessionCookie(t, rec), csrfCookie(t, rec), userID
}

func dataList(t *testing.T, got map[string]any) []map[string]any {
	t.Helper()
	raw, _ := got["data"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		m, _ := item.(map[string]any)
		out = append(out, m)
	}
	return out
}

func findByEmail(list []map[string]any, email string) map[string]any {
	for _, m := range list {
		if m["email"] == email {
			return m
		}
	}
	return nil
}

func TestMembersInvitesEndToEnd(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	ctx := context.Background()

	boot, me, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody,
		map[string]string{"Authorization": "Bearer " + key})
	if boot.Code != http.StatusCreated {
		t.Fatalf("bootstrap: %d %s", boot.Code, boot.Body)
	}
	ownerSession, ownerCSRF := sessionCookie(t, boot), csrfCookie(t, boot)
	ownerID := me["user"].(map[string]any)["id"].(string)

	// The owner sees the one-member list; an admin API key does not.
	rec, got, _ := doSession(t, r, "GET", "/v1/members", ownerSession, ownerCSRF, nil)
	if rec.Code != http.StatusOK || len(dataList(t, got)) != 1 || dataList(t, got)[0]["role"] != "owner" {
		t.Fatalf("list members: %d %s", rec.Code, rec.Body)
	}
	rec, _, eb := doJSON(t, r, "GET", "/v1/members", "", map[string]string{"Authorization": "Bearer " + key})
	if rec.Code != http.StatusForbidden || eb.Error.Code != "forbidden" {
		t.Fatalf("api key list members: %d %s", rec.Code, rec.Body)
	}

	// Session mutations need the CSRF pair.
	rec, _, eb = doSessionJSON(t, r, "POST", "/v1/invites", ownerSession, "", `{"email":"dev@example.com","role":"developer"}`, nil)
	if rec.Code != http.StatusForbidden || eb.Error.Code != "invalid_csrf" {
		t.Fatalf("invite without csrf: %d %s", rec.Code, rec.Body)
	}

	// Invite creation: token shown once, duplicates and members rejected.
	rec, inv, _ := doSessionJSON(t, r, "POST", "/v1/invites", ownerSession, ownerCSRF,
		`{"email":"Dev@Example.com","role":"developer"}`, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create invite: %d %s", rec.Code, rec.Body)
	}
	token, _ := inv["token"].(string)
	inviteID, _ := inv["id"].(string)
	if token == "" || !strings.HasPrefix(inviteID, "inv_") || inv["email"] != "dev@example.com" {
		t.Fatalf("create invite response: %v", inv)
	}
	rec, _, eb = doSessionJSON(t, r, "POST", "/v1/invites", ownerSession, ownerCSRF,
		`{"email":"dev@example.com","role":"viewer"}`, nil)
	if rec.Code != http.StatusConflict || eb.Error.Code != "invite_exists" {
		t.Fatalf("duplicate invite: %d %s", rec.Code, rec.Body)
	}
	rec, _, eb = doSessionJSON(t, r, "POST", "/v1/invites", ownerSession, ownerCSRF,
		`{"email":"sam@example.com","role":"viewer"}`, nil)
	if rec.Code != http.StatusConflict || eb.Error.Code != "already_member" {
		t.Fatalf("invite member: %d %s", rec.Code, rec.Body)
	}
	rec, _, eb = doSessionJSON(t, r, "POST", "/v1/invites", ownerSession, ownerCSRF,
		`{"email":"not-an-email","role":"viewer"}`, nil)
	if rec.Code != http.StatusBadRequest || eb.Error.Code != "invalid_request" {
		t.Fatalf("invite bad email: %d %s", rec.Code, rec.Body)
	}

	// Pending list carries no token.
	rec, got, _ = doSession(t, r, "GET", "/v1/invites", ownerSession, ownerCSRF, nil)
	pending := dataList(t, got)
	if rec.Code != http.StatusOK || len(pending) != 1 || pending[0]["id"] != inviteID {
		t.Fatalf("list invites: %d %s", rec.Code, rec.Body)
	}
	if _, hasToken := pending[0]["token"]; hasToken || strings.Contains(rec.Body.String(), token) {
		t.Fatalf("invite list leaks the token: %s", rec.Body)
	}

	// A wrong token and the right token without account fields fail; the
	// right token with them creates the account and starts a session.
	rec, _, eb = doJSON(t, r, "POST", "/v1/invites/accept", `{"token":"nope"}`, nil)
	if rec.Code != http.StatusBadRequest || eb.Error.Code != "invalid_invite" {
		t.Fatalf("accept bad token: %d %s", rec.Code, rec.Body)
	}
	rec, _, eb = doJSON(t, r, "POST", "/v1/invites/accept", fmt.Sprintf(`{"token":%q}`, token), nil)
	if rec.Code != http.StatusBadRequest || eb.Error.Code != "invalid_request" {
		t.Fatalf("accept without account fields: %d %s", rec.Code, rec.Body)
	}
	acceptBody := fmt.Sprintf(`{"token":%q,"name":"Dev One","password":"correct horse battery"}`, token)
	rec, me, _ = doJSON(t, r, "POST", "/v1/invites/accept", acceptBody, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("accept invite: %d %s", rec.Code, rec.Body)
	}
	devSession, devCSRF := sessionCookie(t, rec), csrfCookie(t, rec)
	devID := me["user"].(map[string]any)["id"].(string)
	projects, _ := me["projects"].([]any)
	if len(projects) != 1 || projects[0].(map[string]any)["role"] != "developer" {
		t.Fatalf("accept me projects: %v", me["projects"])
	}
	rec, _, eb = doJSON(t, r, "POST", "/v1/invites/accept", acceptBody, nil)
	if rec.Code != http.StatusBadRequest || eb.Error.Code != "invalid_invite" {
		t.Fatalf("re-accept invite: %d %s", rec.Code, rec.Body)
	}

	// Role change by the owner, plus the self guards.
	rec, got, _ = doSessionJSON(t, r, "PATCH", "/v1/members/"+devID, ownerSession, ownerCSRF, `{"role":"admin"}`, nil)
	if rec.Code != http.StatusOK || got["role"] != "admin" || got["email"] != "dev@example.com" {
		t.Fatalf("promote dev: %d %s", rec.Code, rec.Body)
	}
	rec, _, eb = doSessionJSON(t, r, "PATCH", "/v1/members/"+ownerID, ownerSession, ownerCSRF, `{"role":"admin"}`, nil)
	if rec.Code != http.StatusBadRequest || eb.Error.Code != "cannot_change_own_role" {
		t.Fatalf("change own role: %d %s", rec.Code, rec.Body)
	}
	rec, _, eb = doSessionJSON(t, r, "DELETE", "/v1/members/"+ownerID, ownerSession, ownerCSRF, "", nil)
	if rec.Code != http.StatusBadRequest || eb.Error.Code != "cannot_remove_self" {
		t.Fatalf("remove self: %d %s", rec.Code, rec.Body)
	}
	rec, _, eb = doSessionJSON(t, r, "PATCH", "/v1/members/"+devID, ownerSession, ownerCSRF, `{"role":"superuser"}`, nil)
	if rec.Code != http.StatusBadRequest || eb.Error.Code != "invalid_request" {
		t.Fatalf("bad role: %d %s", rec.Code, rec.Body)
	}
	rec, _, eb = doSessionJSON(t, r, "DELETE", "/v1/members/usr_missing", ownerSession, ownerCSRF, "", nil)
	if rec.Code != http.StatusNotFound || eb.Error.Code != "member_not_found" {
		t.Fatalf("remove missing member: %d %s", rec.Code, rec.Body)
	}

	// Audit events landed, and none of them carries the invite token.
	for _, typ := range []string{"member.invited", "member.joined", "member.role_changed"} {
		var n int
		if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM events WHERE type = $1`, typ).Scan(&n); err != nil || n != 1 {
			t.Fatalf("events %s count=%d err=%v", typ, n, err)
		}
	}
	var leaked int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM events WHERE data::text LIKE '%' || $1 || '%'`, token).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("events leak the invite token: count=%d err=%v", leaked, err)
	}

	// The owner can make the dev a second owner, then remove them.
	rec, got, _ = doSessionJSON(t, r, "PATCH", "/v1/members/"+devID, ownerSession, ownerCSRF, `{"role":"owner"}`, nil)
	if rec.Code != http.StatusOK || got["role"] != "owner" {
		t.Fatalf("promote dev to owner: %d %s", rec.Code, rec.Body)
	}
	rec, _, _ = doSessionJSON(t, r, "DELETE", "/v1/members/"+devID, ownerSession, ownerCSRF, "", nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("remove dev: %d %s", rec.Code, rec.Body)
	}
	rec, got, _ = doSession(t, r, "GET", "/v1/members", ownerSession, ownerCSRF, nil)
	if rec.Code != http.StatusOK || len(dataList(t, got)) != 1 {
		t.Fatalf("members after removal: %d %s", rec.Code, rec.Body)
	}
	// The removed member receives a separate personal workspace instead of a
	// dead end; naming the old project explicitly still must not reopen it.
	rec, got, _ = doSession(t, r, "GET", "/v1/members", devSession, devCSRF, nil)
	if rec.Code != http.StatusOK || len(dataList(t, got)) != 1 {
		t.Fatalf("removed member personal workspace members: %d %s", rec.Code, rec.Body)
	}
	rec, _, eb = doSession(t, r, "GET", "/v1/members", devSession, devCSRF, map[string]string{"Herald-Project": "acme"})
	if rec.Code != http.StatusNotFound || eb.Error.Code != "project_not_found" {
		t.Fatalf("removed member still reads old project members: %d %s", rec.Code, rec.Body)
	}
	var removedEvents int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM events WHERE type = 'member.removed'`).Scan(&removedEvents); err != nil || removedEvents != 1 {
		t.Fatalf("member.removed events=%d err=%v", removedEvents, err)
	}
}

func TestInviteAcceptExistingAccount(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	ctx := context.Background()

	boot, _, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody,
		map[string]string{"Authorization": "Bearer " + key})
	ownerSession, ownerCSRF := sessionCookie(t, boot), csrfCookie(t, boot)

	createInvite := func(email, role, bySession, byCSRF string) map[string]any {
		t.Helper()
		rec, inv, _ := doSessionJSON(t, r, "POST", "/v1/invites", bySession, byCSRF,
			fmt.Sprintf(`{"email":%q,"role":%q}`, email, role), nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create invite %s: %d %s", email, rec.Code, rec.Body)
		}
		return inv
	}

	// An existing account with no membership: token-only accept says
	// email_taken; accepting signed in as that user joins it.
	insertAccount(t, d, "Second User", "second@example.com", "correct horse battery")
	inv := createInvite("second@example.com", "viewer", ownerSession, ownerCSRF)
	token := inv["token"].(string)
	rec, _, eb := doJSON(t, r, "POST", "/v1/invites/accept",
		fmt.Sprintf(`{"token":%q,"name":"Second User","password":"correct horse battery"}`, token), nil)
	if rec.Code != http.StatusConflict || eb.Error.Code != "email_taken" {
		t.Fatalf("accept existing without session: %d %s", rec.Code, rec.Body)
	}

	// The owner's session is the wrong account for this invite.
	rec, _, eb = doSessionJSON(t, r, "POST", "/v1/invites/accept", ownerSession, ownerCSRF,
		fmt.Sprintf(`{"token":%q}`, token), nil)
	if rec.Code != http.StatusForbidden || eb.Error.Code != "invite_email_mismatch" {
		t.Fatalf("accept as wrong user: %d %s", rec.Code, rec.Body)
	}

	secondSession, secondCSRF, _ := loginCookies(t, r, "second@example.com", "correct horse battery")
	rec, me, _ := doSessionJSON(t, r, "POST", "/v1/invites/accept", secondSession, secondCSRF,
		fmt.Sprintf(`{"token":%q}`, token), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("accept as existing user: %d %s", rec.Code, rec.Body)
	}
	projects, _ := me["projects"].([]any)
	roles := map[string]string{}
	for _, item := range projects {
		project, _ := item.(map[string]any)
		slug, _ := project["slug"].(string)
		role, _ := project["role"].(string)
		roles[slug] = role
	}
	if len(projects) != 2 || roles["acme"] != "viewer" || roles["second-user"] != "owner" {
		t.Fatalf("joined me projects: %v", me["projects"])
	}

	// Revoke: the token dies, the invite leaves the pending list.
	inv2 := createInvite("third@example.com", "developer", ownerSession, ownerCSRF)
	token2 := inv2["token"].(string)
	rec, _, _ = doSessionJSON(t, r, "DELETE", "/v1/invites/"+inv2["id"].(string), ownerSession, ownerCSRF, "", nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("revoke invite: %d %s", rec.Code, rec.Body)
	}
	rec, _, eb = doJSON(t, r, "POST", "/v1/invites/accept",
		fmt.Sprintf(`{"token":%q,"name":"Third","password":"correct horse battery"}`, token2), nil)
	if rec.Code != http.StatusBadRequest || eb.Error.Code != "invalid_invite" {
		t.Fatalf("accept revoked invite: %d %s", rec.Code, rec.Body)
	}
	rec, _, eb = doSessionJSON(t, r, "DELETE", "/v1/invites/"+inv2["id"].(string), ownerSession, ownerCSRF, "", nil)
	if rec.Code != http.StatusNotFound || eb.Error.Code != "invite_not_found" {
		t.Fatalf("re-revoke invite: %d %s", rec.Code, rec.Body)
	}
	rec, got, _ := doSession(t, r, "GET", "/v1/invites", ownerSession, ownerCSRF, nil)
	if rec.Code != http.StatusOK || findByEmail(dataList(t, got), "third@example.com") != nil {
		t.Fatalf("revoked invite still pending: %d %s", rec.Code, rec.Body)
	}

	// Expiry: accept fails, and re-inviting the same email succeeds.
	inv3 := createInvite("third@example.com", "developer", ownerSession, ownerCSRF)
	token3 := inv3["token"].(string)
	if _, err := d.DB.Exec(ctx, `UPDATE project_invites SET expires_at = now() - interval '1 hour' WHERE id = $1`, inv3["id"]); err != nil {
		t.Fatal(err)
	}
	rec, _, eb = doJSON(t, r, "POST", "/v1/invites/accept",
		fmt.Sprintf(`{"token":%q,"name":"Third","password":"correct horse battery"}`, token3), nil)
	if rec.Code != http.StatusBadRequest || eb.Error.Code != "invalid_invite" {
		t.Fatalf("accept expired invite: %d %s", rec.Code, rec.Body)
	}
	inv4 := createInvite("third@example.com", "viewer", ownerSession, ownerCSRF)
	if inv4["token"] == nil || inv4["token"] == token3 {
		t.Fatalf("re-invite after expiry: %v", inv4)
	}
}

func TestMemberRoleGuards(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	ctx := context.Background()

	boot, me, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody,
		map[string]string{"Authorization": "Bearer " + key})
	ownerSession, ownerCSRF := sessionCookie(t, boot), csrfCookie(t, boot)
	ownerID := me["user"].(map[string]any)["id"].(string)

	var projectID string
	if err := d.DB.QueryRow(ctx, `SELECT id FROM projects WHERE slug = 'acme'`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	seedMember := func(name, email, role string) (session, csrf, userID string) {
		t.Helper()
		userID = insertAccount(t, d, name, email, "correct horse battery")
		if err := d.Store.AddMembership(ctx, projectID, userID, role); err != nil {
			t.Fatal(err)
		}
		session, csrf, _ = loginCookies(t, r, email, "correct horse battery")
		return session, csrf, userID
	}
	adminSession, adminCSRF, adminID := seedMember("Admin User", "admin@example.com", "admin")
	viewerSession, viewerCSRF, _ := seedMember("Viewer User", "viewer@example.com", "viewer")

	// Viewers read members but manage nothing.
	rec, got, _ := doSession(t, r, "GET", "/v1/members", viewerSession, viewerCSRF, nil)
	if rec.Code != http.StatusOK || len(dataList(t, got)) != 3 {
		t.Fatalf("viewer list members: %d %s", rec.Code, rec.Body)
	}
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/v1/invites", ""},
		{"POST", "/v1/invites", `{"email":"x@example.com","role":"viewer"}`},
		{"PATCH", "/v1/members/" + adminID, `{"role":"viewer"}`},
	} {
		rec, _, eb := doSessionJSON(t, r, tc.method, tc.path, viewerSession, viewerCSRF, tc.body, nil)
		if rec.Code != http.StatusForbidden || eb.Error.Code != "forbidden" {
			t.Fatalf("viewer %s %s: %d %s", tc.method, tc.path, rec.Code, rec.Body)
		}
	}

	// Admins invite non-owners and change non-owner roles, but owner
	// grants and owner targets are reserved to owners.
	rec, _, eb := doSessionJSON(t, r, "POST", "/v1/invites", adminSession, adminCSRF,
		`{"email":"newowner@example.com","role":"owner"}`, nil)
	if rec.Code != http.StatusForbidden || eb.Error.Code != "forbidden" {
		t.Fatalf("admin invites owner: %d %s", rec.Code, rec.Body)
	}
	rec, _, _ = doSessionJSON(t, r, "POST", "/v1/invites", adminSession, adminCSRF,
		`{"email":"dev2@example.com","role":"developer"}`, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("admin invites developer: %d %s", rec.Code, rec.Body)
	}
	rec, _, eb = doSessionJSON(t, r, "PATCH", "/v1/members/"+ownerID, adminSession, adminCSRF, `{"role":"viewer"}`, nil)
	if rec.Code != http.StatusForbidden || eb.Error.Code != "forbidden" {
		t.Fatalf("admin demotes owner: %d %s", rec.Code, rec.Body)
	}
	rec, _, eb = doSessionJSON(t, r, "PATCH", "/v1/members/"+adminID, adminSession, adminCSRF, `{"role":"owner"}`, nil)
	// Self-change guard fires before the owner-grant guard.
	if rec.Code != http.StatusBadRequest || eb.Error.Code != "cannot_change_own_role" {
		t.Fatalf("admin changes own role: %d %s", rec.Code, rec.Body)
	}
	rec, _, eb = doSessionJSON(t, r, "DELETE", "/v1/members/"+ownerID, adminSession, adminCSRF, "", nil)
	if rec.Code != http.StatusForbidden || eb.Error.Code != "forbidden" {
		t.Fatalf("admin removes owner: %d %s", rec.Code, rec.Body)
	}
	rec, _, _ = doSessionJSON(t, r, "DELETE", "/v1/members/"+adminID, ownerSession, ownerCSRF, "", nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("owner removes admin: %d %s", rec.Code, rec.Body)
	}
}
