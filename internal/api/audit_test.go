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

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type auditEntry struct {
	ID              string         `json:"id"`
	Type            string         `json:"type"`
	SubjectType     string         `json:"subject_type"`
	SubjectID       string         `json:"subject_id"`
	CreatedAt       time.Time      `json:"created_at"`
	ActorAPIKeyID   *string        `json:"actor_api_key_id"`
	ActorAPIKeyName *string        `json:"actor_api_key_name"`
	ActorUserID     *string        `json:"actor_user_id"`
	ActorUserName   *string        `json:"actor_user_name"`
	ActorIP         *string        `json:"actor_ip"`
	Data            map[string]any `json:"data"`
}

func listAudit(t *testing.T, r http.Handler, token, query string) ([]auditEntry, *string) {
	t.Helper()
	rec := jsonRequest(t, r, "GET", "/v1/audit-log?"+query, token, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("audit log (%s): %d %s", query, rec.Code, rec.Body)
	}
	var out struct {
		Data       []auditEntry `json:"data"`
		NextCursor *string      `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("audit log response: %v", err)
	}
	return out.Data, out.NextCursor
}

// onlyAudit returns the single audit row of an exact type and fails if
// the mutation under test emitted zero or several.
func onlyAudit(t *testing.T, r http.Handler, token, typ string) auditEntry {
	t.Helper()
	return onlyAuditQuery(t, r, token, "type="+typ)
}

func onlyAuditQuery(t *testing.T, r http.Handler, token, query string) auditEntry {
	t.Helper()
	entries, _ := listAudit(t, r, token, query)
	if len(entries) != 1 {
		t.Fatalf("audit (%s): got %d rows, want exactly 1 (%v)", query, len(entries), entries)
	}
	return entries[0]
}

func assertAuditKeyActor(t *testing.T, e auditEntry, keyID, keyName, ip string) {
	t.Helper()
	if e.ActorAPIKeyID == nil || *e.ActorAPIKeyID != keyID {
		t.Errorf("%s actor_api_key_id: got %v, want %s", e.Type, e.ActorAPIKeyID, keyID)
	}
	if e.ActorAPIKeyName == nil || *e.ActorAPIKeyName != keyName {
		t.Errorf("%s actor_api_key_name: got %v, want %s", e.Type, e.ActorAPIKeyName, keyName)
	}
	if e.ActorUserID != nil || e.ActorUserName != nil {
		t.Errorf("%s actor user: got %v/%v, want null/null", e.Type, e.ActorUserID, e.ActorUserName)
	}
	if e.ActorIP == nil || *e.ActorIP != ip {
		t.Errorf("%s actor_ip: got %v, want %s", e.Type, e.ActorIP, ip)
	}
}

func assertAuditUserActor(t *testing.T, e auditEntry, userID, name, ip string) {
	t.Helper()
	if e.ActorUserID == nil || *e.ActorUserID != userID {
		t.Errorf("%s actor_user_id: got %v, want %s", e.Type, e.ActorUserID, userID)
	}
	if e.ActorUserName == nil || *e.ActorUserName != name {
		t.Errorf("%s actor_user_name: got %v, want %s", e.Type, e.ActorUserName, name)
	}
	if e.ActorAPIKeyID != nil || e.ActorAPIKeyName != nil {
		t.Errorf("%s actor key: got %v/%v, want null/null", e.Type, e.ActorAPIKeyID, e.ActorAPIKeyName)
	}
	if e.ActorIP == nil || *e.ActorIP != ip {
		t.Errorf("%s actor_ip: got %v, want %s", e.Type, e.ActorIP, ip)
	}
}

func mustStatus(t *testing.T, rec *httptest.ResponseRecorder, want int, what string) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("%s: %d %s, want %d", what, rec.Code, rec.Body, want)
	}
}

// Every admin mutation made with an API key lands exactly one audit row
// naming that key and the peer IP (httptest's default 192.0.2.1).
func TestAuditLogAdminKeyMutations(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	project, firstKey, adminPlain, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_ = project
	r := New(d)

	// API key create + revoke.
	rec := jsonRequest(t, r, "POST", "/v1/api-keys", adminPlain, map[string]any{
		"name": "CI deploy", "scopes": []string{"send"},
	}, nil)
	mustStatus(t, rec, http.StatusCreated, "create api key")
	var createdKey struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createdKey); err != nil {
		t.Fatal(err)
	}
	e := onlyAudit(t, r, adminPlain, "apikey.created")
	assertAuditKeyActor(t, e, firstKey.ID, "First key", "192.0.2.1")
	if e.SubjectType != "api_key" || e.SubjectID != createdKey.ID || e.Data["name"] != "CI deploy" {
		t.Errorf("apikey.created target: %+v data=%v", e, e.Data)
	}

	// Domain create, flags update, provider change, delete.
	rec = jsonRequest(t, r, "POST", "/v1/domains", adminPlain, map[string]any{"name": "example.com"}, nil)
	mustStatus(t, rec, http.StatusCreated, "create domain")
	var dom struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dom); err != nil {
		t.Fatal(err)
	}
	e = onlyAudit(t, r, adminPlain, "domain.created")
	assertAuditKeyActor(t, e, firstKey.ID, "First key", "192.0.2.1")
	if e.SubjectID != dom.ID || e.Data["name"] != "example.com" {
		t.Errorf("domain.created target: %+v data=%v", e, e.Data)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/domains/"+dom.ID, adminPlain, map[string]any{"sending": false}, nil)
	mustStatus(t, rec, http.StatusOK, "update domain flags")
	e = onlyAudit(t, r, adminPlain, "domain.updated")
	assertAuditKeyActor(t, e, firstKey.ID, "First key", "192.0.2.1")

	pv := createSMTPProvider(t, r, adminPlain)
	e = onlyAudit(t, r, adminPlain, "provider.created")
	assertAuditKeyActor(t, e, firstKey.ID, "First key", "192.0.2.1")
	if e.SubjectID != pv.ID {
		t.Errorf("provider.created subject: got %s, want %s", e.SubjectID, pv.ID)
	}

	rec = jsonRequest(t, r, "PATCH", "/v1/domains/"+dom.ID, adminPlain, map[string]any{"provider_id": pv.ID}, nil)
	mustStatus(t, rec, http.StatusOK, "change domain provider")
	e = onlyAudit(t, r, adminPlain, "domain.provider_changed")
	assertAuditKeyActor(t, e, firstKey.ID, "First key", "192.0.2.1")
	if e.Data["provider_id"] != pv.ID {
		t.Errorf("domain.provider_changed data: %v", e.Data)
	}

	rec = jsonRequest(t, r, "DELETE", "/v1/domains/"+dom.ID, adminPlain, nil, nil)
	mustStatus(t, rec, http.StatusNoContent, "delete domain")
	e = onlyAudit(t, r, adminPlain, "domain.deleted")
	assertAuditKeyActor(t, e, firstKey.ID, "First key", "192.0.2.1")

	// Provider update + delete (domain gone, provider not a default).
	rec = jsonRequest(t, r, "PATCH", "/v1/providers/"+pv.ID, adminPlain, map[string]any{"name": "relay two"}, nil)
	mustStatus(t, rec, http.StatusOK, "update provider")
	assertAuditKeyActor(t, onlyAudit(t, r, adminPlain, "provider.updated"), firstKey.ID, "First key", "192.0.2.1")
	rec = jsonRequest(t, r, "DELETE", "/v1/providers/"+pv.ID, adminPlain, nil, nil)
	mustStatus(t, rec, http.StatusNoContent, "delete provider")
	assertAuditKeyActor(t, onlyAudit(t, r, adminPlain, "provider.deleted"), firstKey.ID, "First key", "192.0.2.1")

	// Webhook endpoint lifecycle.
	rec = jsonRequest(t, r, "POST", "/v1/webhook-endpoints", adminPlain, map[string]any{
		"url": "https://example.com/hook", "events": []string{"email.*"},
	}, nil)
	mustStatus(t, rec, http.StatusCreated, "create webhook endpoint")
	var ep struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ep); err != nil {
		t.Fatal(err)
	}
	e = onlyAudit(t, r, adminPlain, "webhook_endpoint.created")
	assertAuditKeyActor(t, e, firstKey.ID, "First key", "192.0.2.1")
	if e.SubjectID != ep.ID {
		t.Errorf("webhook_endpoint.created subject: got %s, want %s", e.SubjectID, ep.ID)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/webhook-endpoints/"+ep.ID, adminPlain, map[string]any{"description": "Billing"}, nil)
	mustStatus(t, rec, http.StatusOK, "update webhook endpoint")
	assertAuditKeyActor(t, onlyAudit(t, r, adminPlain, "webhook_endpoint.updated"), firstKey.ID, "First key", "192.0.2.1")
	rec = jsonRequest(t, r, "POST", "/v1/webhook-endpoints/"+ep.ID+"/rotate-secret", adminPlain, nil, nil)
	mustStatus(t, rec, http.StatusOK, "rotate webhook secret")
	assertAuditKeyActor(t, onlyAudit(t, r, adminPlain, "webhook_endpoint.secret_rotated"), firstKey.ID, "First key", "192.0.2.1")
	rec = jsonRequest(t, r, "DELETE", "/v1/webhook-endpoints/"+ep.ID, adminPlain, nil, nil)
	mustStatus(t, rec, http.StatusNoContent, "delete webhook endpoint")
	assertAuditKeyActor(t, onlyAudit(t, r, adminPlain, "webhook_endpoint.deleted"), firstKey.ID, "First key", "192.0.2.1")

	// Inbound source lifecycle.
	rec = jsonRequest(t, r, "POST", "/v1/inbound-sources", adminPlain, map[string]any{"name": "worker", "type": "push"}, nil)
	mustStatus(t, rec, http.StatusCreated, "create inbound source")
	var src struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &src); err != nil {
		t.Fatal(err)
	}
	e = onlyAudit(t, r, adminPlain, "inbound_source.created")
	assertAuditKeyActor(t, e, firstKey.ID, "First key", "192.0.2.1")
	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+src.ID, adminPlain, map[string]any{"enabled": false}, nil)
	mustStatus(t, rec, http.StatusOK, "update inbound source")
	assertAuditKeyActor(t, onlyAudit(t, r, adminPlain, "inbound_source.updated"), firstKey.ID, "First key", "192.0.2.1")
	rec = jsonRequest(t, r, "POST", "/v1/inbound-sources/"+src.ID+"/rotate-token", adminPlain, nil, nil)
	mustStatus(t, rec, http.StatusOK, "rotate inbound token")
	rotated := onlyAudit(t, r, adminPlain, "inbound_source.token_rotated")
	assertAuditKeyActor(t, rotated, firstKey.ID, "First key", "192.0.2.1")
	if rotated.Data["name"] != "worker" || strings.Contains(fmt.Sprint(rotated.Data), "ins_") {
		t.Errorf("token_rotated data carries the source name only, never a token: %v", rotated.Data)
	}
	rec = jsonRequest(t, r, "DELETE", "/v1/inbound-sources/"+src.ID, adminPlain, nil, nil)
	mustStatus(t, rec, http.StatusNoContent, "delete inbound source")
	assertAuditKeyActor(t, onlyAudit(t, r, adminPlain, "inbound_source.deleted"), firstKey.ID, "First key", "192.0.2.1")

	// Settings changes.
	rec = jsonRequest(t, r, "PATCH", "/v1/settings/retention", adminPlain, map[string]any{"inbound_days": 60}, nil)
	mustStatus(t, rec, http.StatusOK, "patch retention")
	e = onlyAudit(t, r, adminPlain, "settings.retention_changed")
	assertAuditKeyActor(t, e, firstKey.ID, "First key", "192.0.2.1")
	if e.Data["inbound_days"] != float64(60) {
		t.Errorf("retention_changed data: %v", e.Data)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/settings/tracking", adminPlain, map[string]any{"tracking_enabled": true}, nil)
	mustStatus(t, rec, http.StatusOK, "patch tracking")
	assertAuditKeyActor(t, onlyAudit(t, r, adminPlain, "settings.tracking_changed"), firstKey.ID, "First key", "192.0.2.1")
	rec = jsonRequest(t, r, "PUT", "/v1/projects/acme/rate-limits", adminPlain, map[string]any{"key_per_minute": 120, "project_per_minute": 0}, nil)
	mustStatus(t, rec, http.StatusOK, "put rate limits")
	assertAuditKeyActor(t, onlyAudit(t, r, adminPlain, "settings.rate_limits_changed"), firstKey.ID, "First key", "192.0.2.1")
	rec = jsonRequest(t, r, "PATCH", "/v1/settings/alert-thresholds", adminPlain, map[string]any{"bounce_rate": 0.05}, nil)
	mustStatus(t, rec, http.StatusOK, "patch thresholds")
	e = onlyAudit(t, r, adminPlain, "settings.alert_thresholds_changed")
	assertAuditKeyActor(t, e, firstKey.ID, "First key", "192.0.2.1")
	if e.Data["bounce_rate"] != 0.05 {
		t.Errorf("alert_thresholds_changed data: %v", e.Data)
	}

	// Project update, then the created key's revocation by the admin key.
	rec = jsonRequest(t, r, "PATCH", "/v1/projects/acme", adminPlain, map[string]any{"name": "Acme Inc"}, nil)
	mustStatus(t, rec, http.StatusOK, "update project")
	e = onlyAudit(t, r, adminPlain, "project.updated")
	assertAuditKeyActor(t, e, firstKey.ID, "First key", "192.0.2.1")

	rec = jsonRequest(t, r, "DELETE", "/v1/api-keys/"+createdKey.ID, adminPlain, nil, nil)
	mustStatus(t, rec, http.StatusNoContent, "revoke api key")
	e = onlyAudit(t, r, adminPlain, "apikey.revoked")
	assertAuditKeyActor(t, e, firstKey.ID, "First key", "192.0.2.1")
	if e.SubjectID != createdKey.ID {
		t.Errorf("apikey.revoked subject: got %s, want %s", e.SubjectID, createdKey.ID)
	}

	// No operational event leaks into the audit read, and the
	// store-created project row is present with a null actor.
	entries, _ := listAudit(t, r, adminPlain, "limit=200")
	for _, en := range entries {
		if !auditTypeSet[en.Type] {
			t.Errorf("audit log returned non-audit type %s", en.Type)
		}
	}
	e = onlyAudit(t, r, adminPlain, "project.created")
	if e.ActorAPIKeyID != nil || e.ActorUserID != nil || e.ActorIP != nil {
		t.Errorf("store-created project.created actor: got %+v, want all null", e)
	}
}

// Session mutations name the user and the session's peer IP; the read
// endpoint is admin-only and honours actor/type/time filters, cursor
// pagination, and cross-project isolation.
func TestAuditLogSessionMutationsScopeFiltersAndIsolation(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	r := New(d)

	boot, _, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	if boot.Code != http.StatusCreated {
		t.Fatalf("bootstrap: %d %s", boot.Code, boot.Body)
	}
	session, csrf := sessionCookie(t, boot), csrfCookie(t, boot)
	ownerID := ""
	if u, err := d.Store.UserByEmail(ctx, "sam@example.com"); err != nil {
		t.Fatal(err)
	} else {
		ownerID = u.ID
	}
	acme, _, adminPlain, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.AddMembership(ctx, acme.ID, ownerID, "owner"); err != nil {
		t.Fatal(err)
	}
	_, readPlain, err := d.Store.CreateAPIKey(ctx, acme.ID, "reader", []apikey.Scope{apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	globex, _, globexPlain, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_ = globex

	// Invite with an explicit peer IP, the way a proxied dashboard
	// request proves RemoteAddr (not a forwarded header) is recorded.
	inviteReq := httptest.NewRequest("POST", "/v1/invites", strings.NewReader(`{"email":"dev@example.com","role":"developer"}`))
	inviteReq.RemoteAddr = "203.0.113.9:4444"
	inviteReq.Header.Set("Content-Type", "application/json")
	inviteReq.AddCookie(&http.Cookie{Name: "herald_session", Value: session})
	inviteReq.AddCookie(&http.Cookie{Name: "herald_csrf", Value: csrf})
	inviteReq.Header.Set("X-Herald-CSRF", csrf)
	inviteReq.Header.Set("Herald-Project", "acme")
	inviteReq.Header.Set("X-Forwarded-For", "198.51.100.77")
	inviteRec := httptest.NewRecorder()
	r.ServeHTTP(inviteRec, inviteReq)
	mustStatus(t, inviteRec, http.StatusCreated, "session invite")
	var inv struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(inviteRec.Body.Bytes(), &inv); err != nil {
		t.Fatal(err)
	}
	e := onlyAudit(t, r, adminPlain, "member.invited")
	assertAuditUserActor(t, e, ownerID, "Sam Ortiz", "203.0.113.9")
	if e.Data["email"] != "dev@example.com" {
		t.Errorf("member.invited data: %v", e.Data)
	}

	// Revoke the invite, create a key as the session, change a member's
	// role and remove them — all actor_user rows.
	rec, _, _ := doSessionJSON(t, r, "DELETE", "/v1/invites/"+inv.ID, session, csrf, "", map[string]string{"Herald-Project": "acme"})
	mustStatus(t, rec, http.StatusNoContent, "revoke invite")
	assertAuditUserActor(t, onlyAudit(t, r, adminPlain, "member.invite_revoked"), ownerID, "Sam Ortiz", "192.0.2.1")

	rec, _, _ = doSessionJSON(t, r, "POST", "/v1/api-keys", session, csrf, `{"name":"session key","scopes":["send"]}`, map[string]string{"Herald-Project": "acme"})
	mustStatus(t, rec, http.StatusCreated, "session creates api key")
	e = onlyAuditQuery(t, r, adminPlain, "type=apikey.created&actor_type=user")
	assertAuditUserActor(t, e, ownerID, "Sam Ortiz", "192.0.2.1")

	devID := insertAccount(t, d, "Dev", "dev2@example.com", "password-password")
	if err := d.Store.AddMembership(ctx, acme.ID, devID, "developer"); err != nil {
		t.Fatal(err)
	}
	rec, _, _ = doSessionJSON(t, r, "PATCH", "/v1/members/"+devID, session, csrf, `{"role":"admin"}`, map[string]string{"Herald-Project": "acme"})
	mustStatus(t, rec, http.StatusOK, "change member role")
	e = onlyAudit(t, r, adminPlain, "member.role_changed")
	assertAuditUserActor(t, e, ownerID, "Sam Ortiz", "192.0.2.1")
	if e.Data["to_role"] != "admin" || e.Data["from_role"] != "developer" {
		t.Errorf("role_changed data: %v", e.Data)
	}
	rec, _, _ = doSessionJSON(t, r, "DELETE", "/v1/members/"+devID, session, csrf, "", map[string]string{"Herald-Project": "acme"})
	mustStatus(t, rec, http.StatusNoContent, "remove member")
	assertAuditUserActor(t, onlyAudit(t, r, adminPlain, "member.removed"), ownerID, "Sam Ortiz", "192.0.2.1")

	// One API-key-acted row so the actor filters have both kinds:
	// project.updated states the name change already on record? No —
	// drive one here with the admin key.
	rec = jsonRequest(t, r, "PATCH", "/v1/projects/acme", adminPlain, map[string]any{"name": "Acme Inc"}, nil)
	mustStatus(t, rec, http.StatusOK, "admin key updates project")

	// Scope: read and send keys are refused; the admin key and an
	// owner session pass.
	if rec := jsonRequest(t, r, "GET", "/v1/audit-log", readPlain, nil, nil); rec.Code != http.StatusForbidden {
		t.Errorf("read key audit read: %d, want 403", rec.Code)
	}
	_, sendPlain, err := d.Store.CreateAPIKey(ctx, acme.ID, "sender", []apikey.Scope{apikey.Send}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/audit-log", sendPlain, nil, nil); rec.Code != http.StatusForbidden {
		t.Errorf("send key audit read: %d, want 403", rec.Code)
	}
	rec, _, _ = doSessionJSON(t, r, "GET", "/v1/audit-log?limit=1", session, csrf, "", map[string]string{"Herald-Project": "acme"})
	mustStatus(t, rec, http.StatusOK, "session audit read")

	// Filters.
	users, _ := listAudit(t, r, adminPlain, "actor_type=user&limit=200")
	if len(users) == 0 {
		t.Fatal("actor_type=user returned no rows")
	}
	for _, en := range users {
		if en.ActorUserID == nil || en.ActorAPIKeyID != nil {
			t.Errorf("actor_type=user row has wrong actor kind: %+v", en)
		}
	}
	keys, _ := listAudit(t, r, adminPlain, "actor_type=api_key&limit=200")
	if len(keys) != 1 || keys[0].Type != "project.updated" {
		t.Errorf("actor_type=api_key: got %v rows, want the one project.updated", keys)
	}
	mine, _ := listAudit(t, r, adminPlain, "actor_id="+ownerID+"&limit=200")
	if len(mine) != len(users) {
		t.Errorf("actor_id=%s: got %d rows, want %d (the user rows)", ownerID, len(mine), len(users))
	}
	members, _ := listAudit(t, r, adminPlain, "type=member.*&limit=200")
	if len(members) != 4 {
		t.Errorf("type=member.*: got %d rows, want 4", len(members))
	}
	for _, en := range members {
		if !strings.HasPrefix(en.Type, "member.") {
			t.Errorf("type=member.* returned %s", en.Type)
		}
	}
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	none, _ := listAudit(t, r, adminPlain, "from="+future)
	if len(none) != 0 {
		t.Errorf("from=future: got %d rows, want 0", len(none))
	}
	some, _ := listAudit(t, r, adminPlain, "from="+past+"&to="+future+"&limit=200")
	if len(some) == 0 {
		t.Errorf("from=past&to=future: got 0 rows, want the log")
	}

	// Invalid filters are 400 invalid_filter (unknown type, non-audit
	// namespace, bad actor_type, bad timestamps, inverted range).
	for _, q := range []string{
		"type=bogus.created",
		"type=email.*",
		"type=member.bogus",
		"actor_type=robot",
		"from=garbage",
		"to=garbage",
		"from=" + future + "&to=" + past,
	} {
		rec := jsonRequest(t, r, "GET", "/v1/audit-log?"+q, adminPlain, nil, nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("audit ?%s: %d, want 400", q, rec.Code)
		}
	}

	// Pagination: two-row pages walk the log without repeats or gaps.
	page1, next := listAudit(t, r, adminPlain, "limit=2")
	if len(page1) != 2 || next == nil || *next == "" {
		t.Fatalf("first page: %d rows next=%v, want 2 rows and a cursor", len(page1), next)
	}
	page2, _ := listAudit(t, r, adminPlain, "limit=2&cursor="+*next)
	if len(page2) == 0 || page2[0].ID == page1[1].ID {
		t.Fatalf("second page repeats the first: %v", page2)
	}
	seen := map[string]bool{page1[0].ID: true, page1[1].ID: true}
	for _, en := range page2 {
		if seen[en.ID] {
			t.Errorf("cursor page repeated row %s", en.ID)
		}
	}

	// Cross-project isolation: globex sees only its own rows, and an
	// acme cursor is invalid there.
	gentries, _ := listAudit(t, r, globexPlain, "limit=200")
	for _, en := range gentries {
		if en.Type == "member.invited" || en.SubjectID == acme.ID {
			t.Errorf("globex audit log leaked an acme row: %+v", en)
		}
	}
	if len(gentries) == 0 {
		t.Error("globex audit log is empty, want its project.created row")
	}
	rec = jsonRequest(t, r, "GET", "/v1/audit-log?cursor="+page1[0].ID, globexPlain, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("foreign cursor: %d, want 400", rec.Code)
	}
}

func TestAuditLogExportJSONLCSVAndIsolation(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	proj, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	other, _, otherKey, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	for i := 0; i < 3; i++ {
		if _, err := d.Store.AppendAuditRecord(ctx, store.AuditRecordInput{
			ProjectID: &proj.ID, ActorType: "user", ActorID: "usr_1", ActorName: "=CMD()",
			Action: "thing.done", ResourceType: "thing", ResourceID: fmt.Sprint(i),
			Details: json.RawMessage(`{"i":1}`),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.Store.AppendAuditRecord(ctx, store.AuditRecordInput{ProjectID: &other.ID, Action: "other.project"}); err != nil {
		t.Fatal(err)
	}

	// JSONL page 1 + cursor.
	rec := jsonRequest(t, r, "GET", "/v1/audit-log/export?limit=2", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("export jsonl: %d %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/x-ndjson" {
		t.Fatalf("jsonl content type %q", ct)
	}
	lines := strings.Split(strings.TrimSpace(rec.Body.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("jsonl page1 lines=%d body=%q", len(lines), rec.Body.String())
	}
	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	if first["prev_hash"] == "" || first["record_hash"] == "" || first["action"] != "thing.done" {
		t.Fatalf("jsonl row: %v", first)
	}
	cursor := rec.Header().Get("X-Next-Cursor")
	if cursor == "" {
		t.Fatal("missing X-Next-Cursor")
	}
	rec = jsonRequest(t, r, "GET", "/v1/audit-log/export?limit=2&cursor="+cursor, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("export page2: %d %s", rec.Code, rec.Body)
	}
	lines = strings.Split(strings.TrimSpace(rec.Body.String()), "\n")
	if len(lines) != 1 || rec.Header().Get("X-Next-Cursor") != "" {
		t.Fatalf("jsonl page2: lines=%d cursor=%q body=%q", len(lines), rec.Header().Get("X-Next-Cursor"), rec.Body.String())
	}

	// CSV with formula neutralization.
	rec = jsonRequest(t, r, "GET", "/v1/audit-log/export?format=csv", key, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("export csv: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), "'=CMD()") {
		t.Fatalf("csv formula not neutralized: %q", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "\n=CMD()") || strings.Contains(rec.Body.String(), ",=CMD()") {
		t.Fatalf("csv contains raw formula cell: %q", rec.Body.String())
	}

	// Cross-project isolation + action filter.
	rec = jsonRequest(t, r, "GET", "/v1/audit-log/export?action=other.project", key, nil, nil)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "" {
		t.Fatalf("other project leaked into acme export: %d %q", rec.Code, rec.Body.String())
	}
	rec = jsonRequest(t, r, "GET", "/v1/audit-log/export?action=other.project", otherKey, nil, nil)
	if !strings.Contains(rec.Body.String(), "other.project") {
		t.Fatalf("globex export missing its record: %q", rec.Body.String())
	}
	// Bad cursor / format / limit.
	for _, q := range []string{"/v1/audit-log/export?format=xml", "/v1/audit-log/export?limit=0", "/v1/audit-log/export?limit=1001", "/v1/audit-log/export?cursor=bogus"} {
		rec = jsonRequest(t, r, "GET", q, key, nil, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d want 400", q, rec.Code)
		}
	}
}

func TestInstanceAuditLogExportOperatorToken(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	proj, _, _, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	// Instance-scoped record (no project) and a real deleted-project
	// record: neither is reachable from the project-scoped export.
	if _, err := d.Store.AppendAuditRecord(ctx, store.AuditRecordInput{
		ActorType: "user", ActorID: "usr_1", ActorName: "Sam", Action: "oidc.login",
		ResourceType: "user", ResourceID: "usr_1", Details: json.RawMessage(`{"issuer":"https://issuer.example"}`),
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.Store.DeleteProject(ctx, "acme"); err != nil {
		t.Fatal(err)
	}
	_ = proj
	r := New(d)

	orig := operatorTokenEnv
	t.Cleanup(func() { operatorTokenEnv = orig })

	hdr := func(tok string) map[string]string {
		if tok == "" {
			return nil
		}
		return map[string]string{"X-Herald-Operator-Token": tok}
	}
	// Unconfigured operator token: the route does not exist.
	operatorTokenEnv = func() string { return "" }
	if rec, eb := do(t, r, "GET", "/v1/instance/audit-log/export", hdr("anything")); rec.Code != http.StatusNotFound || eb.Error.Code != "not_found" {
		t.Fatalf("unconfigured operator export: %d %q want 404 not_found", rec.Code, eb.Error.Code)
	}
	// Configured: missing and wrong tokens are 403.
	operatorTokenEnv = func() string { return "op-secret" }
	for _, tok := range []string{"", "wrong"} {
		if rec, eb := do(t, r, "GET", "/v1/instance/audit-log/export", hdr(tok)); rec.Code != http.StatusForbidden || eb.Error.Code != "invalid_operator_token" {
			t.Fatalf("operator export token %q: %d %q want 403 invalid_operator_token", tok, rec.Code, eb.Error.Code)
		}
	}
	// Correct token: JSONL export carries both the instance-scoped
	// oidc.login and the deleted-project project.deleted records.
	rec, _ := do(t, r, "GET", "/v1/instance/audit-log/export", hdr("op-secret"))
	if rec.Code != http.StatusOK {
		t.Fatalf("operator export jsonl: %d %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"oidc.login"`) || !strings.Contains(body, `"project.deleted"`) {
		t.Fatalf("operator jsonl missing records: %q", body)
	}
	// CSV with the correct token carries both too.
	rec, _ = do(t, r, "GET", "/v1/instance/audit-log/export?format=csv", hdr("op-secret"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "oidc.login") || !strings.Contains(rec.Body.String(), "project.deleted") {
		t.Fatalf("operator export csv: %d %q", rec.Code, rec.Body.String())
	}
	// Action filter narrows to the instance-scoped record.
	rec, _ = do(t, r, "GET", "/v1/instance/audit-log/export?action=oidc.login", hdr("op-secret"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "oidc.login") || strings.Contains(rec.Body.String(), "project.deleted") {
		t.Fatalf("operator export action filter: %d %q", rec.Code, rec.Body.String())
	}
}
