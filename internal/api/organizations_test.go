package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func orgDo(t *testing.T, h http.Handler, method, path, body, cookie, csrf string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var rdr *strings.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	} else {
		rdr = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, rdr)
	req.Header.Set("Content-Type", "application/json")
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: "herald_session", Value: cookie})
	}
	if csrf != "" {
		req.AddCookie(&http.Cookie{Name: "herald_csrf", Value: csrf})
		req.Header.Set("X-Herald-CSRF", csrf)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func TestOrganizations(t *testing.T) {
	r := New(deps(testdb.New(t)))
	boot, me, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	if boot.Code != 201 {
		t.Fatalf("bootstrap %d %s", boot.Code, boot.Body)
	}
	cookie, csrf := sessionCookie(t, boot), csrfCookie(t, boot)
	uid := me["user"].(map[string]any)["id"].(string)

	rec, org := orgDo(t, r, "POST", "/v1/organizations", `{"name":"Acme Agency"}`, cookie, csrf)
	if rec.Code != 201 || org["role"] != "owner" {
		t.Fatalf("create org %d %v", rec.Code, org)
	}
	orgID := org["id"].(string)
	if !strings.HasPrefix(orgID, "org_") {
		t.Fatalf("org id %q", orgID)
	}

	rec, list := orgDo(t, r, "GET", "/v1/organizations", "", cookie, csrf)
	if rec.Code != 200 || len(list["organizations"].([]any)) != 1 {
		t.Fatalf("list %d %v", rec.Code, list)
	}

	// Foreign org is indistinguishable from unknown.
	rec, _ = orgDo(t, r, "GET", "/v1/organizations/org_nope", "", cookie, csrf)
	if rec.Code != 404 {
		t.Fatalf("unknown org %d", rec.Code)
	}

	// Removing the sole owner is refused.
	rec, _ = orgDo(t, r, "DELETE", "/v1/organizations/"+orgID+"/members/"+uid, "", cookie, csrf)
	if rec.Code != 409 {
		t.Fatalf("last owner %d %s", rec.Code, rec.Body)
	}

	// Unknown member email.
	rec, _ = orgDo(t, r, "POST", "/v1/organizations/"+orgID+"/members", `{"email":"ghost@example.com"}`, cookie, csrf)
	if rec.Code != 404 {
		t.Fatalf("ghost member %d", rec.Code)
	}

	// API key / no session cannot reach orgs.
	rec, _ = orgDo(t, r, "GET", "/v1/organizations", "", "", "")
	if rec.Code != 401 {
		t.Fatalf("unauth %d", rec.Code)
	}

	// Detail shape.
	rec, detail := orgDo(t, r, "GET", "/v1/organizations/"+orgID, "", cookie, csrf)
	if rec.Code != 200 || len(detail["members"].([]any)) != 1 || len(detail["projects"].([]any)) != 0 {
		t.Fatalf("detail %d %v", rec.Code, detail)
	}
}

func TestOrganizationsLastOwnerAndProjectAssignment(t *testing.T) {
	d := deps(testdb.New(t))
	r := New(d)
	ctx := context.Background()
	boot, me, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	if boot.Code != 201 {
		t.Fatalf("bootstrap %d %s", boot.Code, boot.Body)
	}
	cookie, csrf := sessionCookie(t, boot), csrfCookie(t, boot)
	uid := me["user"].(map[string]any)["id"].(string)

	adminID := insertAccount(t, d, "Admin Amy", "amy@example.com", "correct horse battery")
	devID := insertAccount(t, d, "Dev Dan", "dan@example.com", "correct horse battery")

	rec, org := orgDo(t, r, "POST", "/v1/organizations", `{"name":"Agency"}`, cookie, csrf)
	if rec.Code != 201 {
		t.Fatalf("create org %d %s", rec.Code, rec.Body)
	}
	orgID := org["id"].(string)

	// (b) The sole owner cannot demote themselves (409 last_owner).
	rec, _ = orgDo(t, r, "POST", "/v1/organizations/"+orgID+"/members", `{"email":"sam@example.com","role":"admin"}`, cookie, csrf)
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "last_owner") {
		t.Fatalf("sole-owner demote: %d %s, want 409 last_owner", rec.Code, rec.Body)
	}

	// Owner adds Amy as admin and Dan as member.
	for _, m := range []struct{ email, role string }{
		{"amy@example.com", "admin"},
		{"dan@example.com", "member"},
	} {
		rec, _ := orgDo(t, r, "POST", "/v1/organizations/"+orgID+"/members", fmt.Sprintf(`{"email":%q,"role":%q}`, m.email, m.role), cookie, csrf)
		if rec.Code != 200 {
			t.Fatalf("add %s: %d %s", m.email, rec.Code, rec.Body)
		}
	}
	amyCookie, amyCSRF, _ := loginCookies(t, r, "amy@example.com", "correct horse battery")
	danCookie, danCSRF, _ := loginCookies(t, r, "dan@example.com", "correct horse battery")

	// (a) An org admin cannot demote the owner.
	rec, _ = orgDo(t, r, "POST", "/v1/organizations/"+orgID+"/members", `{"email":"sam@example.com","role":"member"}`, amyCookie, amyCSRF)
	if rec.Code != 403 {
		t.Fatalf("admin demote owner: %d %s, want 403", rec.Code, rec.Body)
	}
	// Nor can an org admin remove the owner.
	rec, _ = orgDo(t, r, "DELETE", "/v1/organizations/"+orgID+"/members/"+uid, "", amyCookie, amyCSRF)
	if rec.Code != 403 && rec.Code != 409 {
		t.Fatalf("admin remove owner: %d %s, want 403/409", rec.Code, rec.Body)
	}
	var ownerRole string
	if err := d.DB.QueryRow(ctx, `SELECT role FROM organization_memberships WHERE organization_id=$1 AND user_id=$2`, orgID, uid).Scan(&ownerRole); err != nil || ownerRole != "owner" {
		t.Fatalf("owner role after admin attempts: %q err=%v, want owner intact", ownerRole, err)
	}

	// (c) Project assignment requires owner/admin on BOTH memberships.
	proj, _, _, err := d.Store.CreateProject(ctx, "grouped", "Grouped", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	insertPM := func(userID, role string) {
		t.Helper()
		if _, err := d.DB.Exec(ctx, `INSERT INTO project_memberships (project_id, user_id, role) VALUES ($1,$2,$3)`, proj.ID, userID, role); err != nil {
			t.Fatal(err)
		}
	}
	insertPM(uid, "owner")
	insertPM(adminID, "viewer") // org admin, but only a project viewer
	insertPM(devID, "developer")
	// Dan is only an org member.
	_ = danCookie
	_ = danCSRF

	assignedOrg := func() string {
		var v *string
		if err := d.DB.QueryRow(ctx, `SELECT organization_id FROM projects WHERE id=$1`, proj.ID).Scan(&v); err != nil {
			t.Fatal(err)
		}
		if v == nil {
			return ""
		}
		return *v
	}

	// Viewer (project) + admin (org) cannot assign.
	rec, _ = orgDo(t, r, "POST", "/v1/organizations/"+orgID+"/projects", fmt.Sprintf(`{"project_id":%q}`, proj.ID), amyCookie, amyCSRF)
	if rec.Code != 404 || assignedOrg() != "" {
		t.Fatalf("project viewer assign: %d org=%q, want 404/unassigned", rec.Code, assignedOrg())
	}
	// Developer (project) + org member cannot assign either.
	rec, _ = orgDo(t, r, "POST", "/v1/organizations/"+orgID+"/projects", fmt.Sprintf(`{"project_id":%q}`, proj.ID), danCookie, danCSRF)
	if rec.Code != 403 || assignedOrg() != "" {
		t.Fatalf("project developer/org member assign: %d org=%q, want 403/unassigned", rec.Code, assignedOrg())
	}
	// Owner on both memberships can assign.
	rec, _ = orgDo(t, r, "POST", "/v1/organizations/"+orgID+"/projects", fmt.Sprintf(`{"project_id":%q}`, proj.ID), cookie, csrf)
	if rec.Code != 204 || assignedOrg() != orgID {
		t.Fatalf("owner assign: %d org=%q, want 204/assigned", rec.Code, assignedOrg())
	}
	// Project viewer cannot unassign.
	rec, _ = orgDo(t, r, "DELETE", "/v1/organizations/"+orgID+"/projects/"+proj.ID, "", amyCookie, amyCSRF)
	if rec.Code != 404 || assignedOrg() != orgID {
		t.Fatalf("project viewer unassign: %d org=%q, want 404/still assigned", rec.Code, assignedOrg())
	}
	// Owner can unassign.
	rec, _ = orgDo(t, r, "DELETE", "/v1/organizations/"+orgID+"/projects/"+proj.ID, "", cookie, csrf)
	if rec.Code != 204 || assignedOrg() != "" {
		t.Fatalf("owner unassign: %d org=%q, want 204/unassigned", rec.Code, assignedOrg())
	}

	// (b, concurrent) Two owners concurrently removing each other: the
	// membership lock serializes them, so exactly one removal lands and
	// the org keeps exactly one owner. The loser answers 409 last_owner
	// when it reaches the store, or 404 organization_not_found when its
	// membership is already gone before loadOrg runs (a non-member
	// cannot see the org); either way it did not remove the last owner.
	rec, _ = orgDo(t, r, "POST", "/v1/organizations/"+orgID+"/members", `{"email":"amy@example.com","role":"owner"}`, cookie, csrf)
	if rec.Code != 200 {
		t.Fatalf("promote amy to owner: %d %s", rec.Code, rec.Body)
	}
	codes := make([]int, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		r1, _ := orgDo(t, r, "DELETE", "/v1/organizations/"+orgID+"/members/"+adminID, "", cookie, csrf)
		codes[0] = r1.Code
	}()
	go func() {
		defer wg.Done()
		r2, _ := orgDo(t, r, "DELETE", "/v1/organizations/"+orgID+"/members/"+uid, "", amyCookie, amyCSRF)
		codes[1] = r2.Code
	}()
	wg.Wait()
	winners, losers := 0, 0
	for _, code := range codes {
		switch code {
		case 204:
			winners++
		case 409, 404:
			losers++
		}
	}
	if winners != 1 || losers != 1 {
		t.Fatalf("concurrent owner removals: %v, want one 204 and one 409/404 loser", codes)
	}
	var owners int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM organization_memberships WHERE organization_id=$1 AND role='owner'`, orgID).Scan(&owners); err != nil || owners != 1 {
		t.Fatalf("owners after concurrent removals=%d err=%v, want exactly 1", owners, err)
	}

	// Removed caller cannot use stale callerRole to re-add or remove members.
	bystanderID := insertAccount(t, d, "Bystander Bob", "bob@example.com", "correct horse battery")
	if err := d.Store.AddOrganizationMember(ctx, orgID, bystanderID, "owner", devID, "owner"); err != store.ErrOrgForbidden {
		t.Fatalf("removed caller AddOrganizationMember err=%v, want ErrOrgForbidden", err)
	}
	if err := d.Store.RemoveOrganizationMember(ctx, orgID, bystanderID, "owner", devID); err != store.ErrOrgForbidden {
		t.Fatalf("removed caller RemoveOrganizationMember err=%v, want ErrOrgForbidden", err)
	}

	// Project assignment cannot move a project directly from another org without unassigning first.
	var survivingOwner string
	if err := d.DB.QueryRow(ctx, `SELECT user_id FROM organization_memberships WHERE organization_id=$1 AND role='owner'`, orgID).Scan(&survivingOwner); err != nil {
		t.Fatalf("read surviving org1 owner: %v", err)
	}
	org1Cookie, org1CSRF := cookie, csrf
	if survivingOwner == adminID {
		org1Cookie, org1CSRF = amyCookie, amyCSRF
		if _, err := d.DB.Exec(ctx, `UPDATE project_memberships SET role='owner' WHERE project_id=$1 AND user_id=$2`, proj.ID, adminID); err != nil {
			t.Fatal(err)
		}
	}
	bobCookie, bobCSRF, _ := loginCookies(t, r, "bob@example.com", "correct horse battery")
	rec, org2 := orgDo(t, r, "POST", "/v1/organizations", `{"name":"Rival Agency"}`, bobCookie, bobCSRF)
	if rec.Code != 201 {
		t.Fatalf("create org2 %d %s", rec.Code, rec.Body)
	}
	org2ID := org2["id"].(string)
	rec, _ = orgDo(t, r, "POST", "/v1/organizations/"+orgID+"/projects", fmt.Sprintf(`{"project_id":%q}`, proj.ID), org1Cookie, org1CSRF)
	if rec.Code != 204 || assignedOrg() != orgID {
		t.Fatalf("assign to org1: %d org=%q", rec.Code, assignedOrg())
	}
	insertPM(bystanderID, "admin")
	rec, _ = orgDo(t, r, "POST", "/v1/organizations/"+org2ID+"/projects", fmt.Sprintf(`{"project_id":%q}`, proj.ID), bobCookie, bobCSRF)
	if rec.Code != 404 || assignedOrg() != orgID {
		t.Fatalf("cross-org hijack assign: %d org=%q, want 404 and project still in org1", rec.Code, assignedOrg())
	}
	rec, _ = orgDo(t, r, "DELETE", "/v1/organizations/"+orgID+"/projects/"+proj.ID, "", org1Cookie, org1CSRF)
	if rec.Code != 204 || assignedOrg() != "" {
		t.Fatalf("unassign from org1: %d org=%q", rec.Code, assignedOrg())
	}
	rec, _ = orgDo(t, r, "POST", "/v1/organizations/"+org2ID+"/projects", fmt.Sprintf(`{"project_id":%q}`, proj.ID), bobCookie, bobCSRF)
	if rec.Code != 204 || assignedOrg() != org2ID {
		t.Fatalf("assign to org2 after unassign: %d org=%q, want 204/org2", rec.Code, assignedOrg())
	}
}
