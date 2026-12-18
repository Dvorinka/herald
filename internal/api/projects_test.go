package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestProjectLifecycle(t *testing.T) {
	d := deps(testdb.New(t))
	adminToken := projectAndKey(t, d)
	r := New(d)

	// Non-admin scope is rejected by need(admin).
	rec := jsonRequest(t, r, "GET", "/v1/projects", adminToken, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list projects: %d %s", rec.Code, bodyForLog(rec))
	}

	rec = jsonRequest(t, r, "POST", "/v1/projects", adminToken, map[string]any{
		"slug": "Second_App", "name": "Bad slug",
	}, nil)
	if rec.Code != http.StatusBadRequest || apiKeyErrorCode(t, rec) != "invalid_request" {
		t.Fatalf("bad slug: %d %s", rec.Code, bodyForLog(rec))
	}

	rec = jsonRequest(t, r, "POST", "/v1/projects", adminToken, map[string]any{
		"slug": "second-app", "name": "Second App",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create project: %d %s", rec.Code, bodyForLog(rec))
	}
	var created struct {
		Project struct {
			Slug string `json:"slug"`
			Name string `json:"name"`
		} `json:"project"`
		APIKey struct {
			Key    string   `json:"key"`
			Scopes []string `json:"scopes"`
		} `json:"api_key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Project.Slug != "second-app" || !generatedKeyShape.MatchString(created.APIKey.Key) {
		t.Fatalf("bad create response: %+v", created)
	}
	secondToken := created.APIKey.Key

	// Duplicate slug conflicts.
	rec = jsonRequest(t, r, "POST", "/v1/projects", adminToken, map[string]any{
		"slug": "second-app", "name": "Again",
	}, nil)
	if rec.Code != http.StatusConflict || apiKeyErrorCode(t, rec) != "already_exists" {
		t.Fatalf("duplicate slug: %d %s", rec.Code, bodyForLog(rec))
	}

	// Get + rename.
	rec = jsonRequest(t, r, "GET", "/v1/projects/second-app", adminToken, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get project: %d", rec.Code)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/projects/second-app", adminToken, map[string]any{"name": "Renamed"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rename project: %d %s", rec.Code, bodyForLog(rec))
	}
	rec = jsonRequest(t, r, "GET", "/v1/projects/nope", adminToken, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown project: %d", rec.Code)
	}

	// Deleting your own project is refused; deleting the other works and its key dies.
	var listed struct {
		Data []struct {
			Slug string `json:"slug"`
		} `json:"data"`
	}
	ownSlug := ""
	if rec2 := jsonRequest(t, r, "GET", "/v1/projects", adminToken, nil, nil); json.Unmarshal(rec2.Body.Bytes(), &listed) == nil {
		for _, pr := range listed.Data {
			if pr.Slug != "second-app" {
				ownSlug = pr.Slug
			}
		}
	}
	rec = jsonRequest(t, r, "DELETE", "/v1/projects/"+ownSlug, adminToken, nil, nil)
	if rec.Code != http.StatusBadRequest || apiKeyErrorCode(t, rec) != "cannot_delete_current_project" {
		t.Fatalf("delete own: %d %s", rec.Code, bodyForLog(rec))
	}
	rec = jsonRequest(t, r, "DELETE", "/v1/projects/second-app", adminToken, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete project: %d %s", rec.Code, bodyForLog(rec))
	}
	rec = jsonRequest(t, r, "GET", "/v1/projects", secondToken, nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("deleted project's key still works: %d", rec.Code)
	}
}

func TestProjectDefaultProvider(t *testing.T) {
	d := deps(testdb.New(t))
	adminToken := projectAndKey(t, d)
	r := New(d)
	provider := createSMTPProvider(t, r, adminToken)

	type projectBody struct {
		Slug              string  `json:"slug"`
		Name              string  `json:"name"`
		DefaultProviderID *string `json:"default_provider_id"`
	}
	get := func() projectBody {
		t.Helper()
		rec := jsonRequest(t, r, "GET", "/v1/projects/acme", adminToken, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("get project: %d %s", rec.Code, bodyForLog(rec))
		}
		var p projectBody
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := get(); p.DefaultProviderID != nil {
		t.Fatalf("new project default = %v, want null", *p.DefaultProviderID)
	}

	// Set the default; the name is untouched.
	rec := jsonRequest(t, r, "PATCH", "/v1/projects/acme", adminToken, map[string]any{
		"default_provider_id": provider.ID,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("set default: %d %s", rec.Code, bodyForLog(rec))
	}
	if p := get(); p.DefaultProviderID == nil || *p.DefaultProviderID != provider.ID || p.Name != "Acme" {
		t.Fatalf("after set: %+v, want default %s and name Acme", p, provider.ID)
	}

	// A provider that is a project default cannot be deleted.
	rec = jsonRequest(t, r, "DELETE", "/v1/providers/"+provider.ID, adminToken, nil, nil)
	if rec.Code != http.StatusConflict || apiKeyErrorCode(t, rec) != "provider_in_use" {
		t.Fatalf("delete default provider: %d %s", rec.Code, bodyForLog(rec))
	}

	// Unknown, empty and foreign ids are refused; a foreign provider is one
	// owned by another project.
	rec = jsonRequest(t, r, "PATCH", "/v1/projects/acme", adminToken, map[string]any{
		"default_provider_id": "pv_nope",
	}, nil)
	if rec.Code != http.StatusBadRequest || apiKeyErrorCode(t, rec) != "invalid_provider_id" {
		t.Fatalf("unknown default: %d %s", rec.Code, bodyForLog(rec))
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/projects/acme", adminToken, map[string]any{
		"default_provider_id": "",
	}, nil)
	if rec.Code != http.StatusBadRequest || apiKeyErrorCode(t, rec) != "invalid_provider_id" {
		t.Fatalf("empty default: %d %s", rec.Code, bodyForLog(rec))
	}
	rec = jsonRequest(t, r, "POST", "/v1/projects", adminToken, map[string]any{
		"slug": "other-app", "name": "Other App",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create other project: %d %s", rec.Code, bodyForLog(rec))
	}
	var other struct {
		APIKey struct {
			Key string `json:"key"`
		} `json:"api_key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &other); err != nil {
		t.Fatal(err)
	}
	foreign := createSMTPProvider(t, r, other.APIKey.Key)
	rec = jsonRequest(t, r, "PATCH", "/v1/projects/acme", adminToken, map[string]any{
		"default_provider_id": foreign.ID,
	}, nil)
	if rec.Code != http.StatusBadRequest || apiKeyErrorCode(t, rec) != "invalid_provider_id" {
		t.Fatalf("foreign default: %d %s", rec.Code, bodyForLog(rec))
	}

	// An empty patch updates nothing; a name-only patch keeps the default.
	rec = jsonRequest(t, r, "PATCH", "/v1/projects/acme", adminToken, map[string]any{}, nil)
	if rec.Code != http.StatusBadRequest || apiKeyErrorCode(t, rec) != "invalid_request" {
		t.Fatalf("empty patch: %d %s", rec.Code, bodyForLog(rec))
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/projects/acme", adminToken, map[string]any{"name": "Acme Two"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rename: %d %s", rec.Code, bodyForLog(rec))
	}
	if p := get(); p.DefaultProviderID == nil || *p.DefaultProviderID != provider.ID || p.Name != "Acme Two" {
		t.Fatalf("after rename: %+v, want default kept and name Acme Two", p)
	}

	// Explicit null clears the default; the provider can then be deleted.
	rec = jsonRequest(t, r, "PATCH", "/v1/projects/acme", adminToken, map[string]any{
		"default_provider_id": nil,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear default: %d %s", rec.Code, bodyForLog(rec))
	}
	if p := get(); p.DefaultProviderID != nil {
		t.Fatalf("after clear: %+v, want null default", p)
	}
	rec = jsonRequest(t, r, "DELETE", "/v1/providers/"+provider.ID, adminToken, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete cleared provider: %d %s", rec.Code, bodyForLog(rec))
	}
}

// The first-run bootstrap owner has no project membership. Creating the
// first project from the dashboard session must work, make the creator
// its owner, and unlock the project-scoped routes; until then only
// project creation is open to that session.
func TestProjectlessSessionCreatesFirstProject(t *testing.T) {
	r := New(deps(testdb.New(t)))
	boot, _, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	if boot.Code != http.StatusCreated {
		t.Fatalf("bootstrap: %d %s", boot.Code, bodyForLog(boot))
	}
	cookie, csrf := sessionCookie(t, boot), csrfCookie(t, boot)
	do := func(method, path, body string, extra map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.AddCookie(&http.Cookie{Name: "herald_session", Value: cookie})
		req.AddCookie(&http.Cookie{Name: "herald_csrf", Value: csrf})
		req.Header.Set("X-Herald-CSRF", csrf)
		for k, v := range extra {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	if rec := do("GET", "/v1/projects", "", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("projectless list projects: %d %s, want 403", rec.Code, bodyForLog(rec))
	} else if apiKeyErrorCode(t, rec) != "forbidden" {
		t.Fatalf("projectless list projects code: %s", bodyForLog(rec))
	}
	if rec := do("GET", "/v1/emails", "", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("projectless list emails: %d %s, want 403", rec.Code, bodyForLog(rec))
	}
	if rec := do("GET", "/v1/members", "", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("projectless list members: %d %s, want 403", rec.Code, bodyForLog(rec))
	}

	rec := do("POST", "/v1/projects", `{"slug":"first-app","name":"First App"}`, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create first project: %d %s", rec.Code, bodyForLog(rec))
	}
	var created struct {
		Project struct {
			Slug string `json:"slug"`
		} `json:"project"`
		APIKey struct {
			Key string `json:"key"`
		} `json:"api_key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Project.Slug != "first-app" || !generatedKeyShape.MatchString(created.APIKey.Key) {
		t.Fatalf("bad create response: %+v", created)
	}

	// The creator is now the project's owner and project routes resolve.
	if rec := do("GET", "/v1/me", "", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"slug":"first-app"`) || !strings.Contains(rec.Body.String(), `"role":"owner"`) {
		t.Fatalf("me after create: %d %s", rec.Code, bodyForLog(rec))
	}
	if rec := do("GET", "/v1/projects", "", map[string]string{"Herald-Project": "first-app"}); rec.Code != http.StatusOK {
		t.Fatalf("list projects after create: %d %s", rec.Code, bodyForLog(rec))
	}
	if rec := do("GET", "/v1/emails", "", map[string]string{"Herald-Project": "first-app"}); rec.Code != http.StatusOK {
		t.Fatalf("list emails after create: %d %s", rec.Code, bodyForLog(rec))
	}
}
