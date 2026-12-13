package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
