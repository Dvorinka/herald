package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestProjectLifecycle(t *testing.T) {
	d := deps(testdb.New(t))
	proj, _, adminToken, err := d.Store.CreateProject(context.Background(), "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, granularToken, err := d.Store.CreateAPIKey(context.Background(), proj.ID, "lifecycle", []apikey.Scope{apikey.ProjectsAdmin}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	_, readerToken, err := d.Store.CreateAPIKey(context.Background(), proj.ID, "reader", []apikey.Scope{apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	// A project admin key sees its own project, not every tenant on the instance.
	rec := jsonRequest(t, r, "GET", "/v1/projects", adminToken, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list projects: %d %s", rec.Code, bodyForLog(rec))
	}
	var listed struct {
		Data []struct {
			Slug string `json:"slug"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil || len(listed.Data) != 1 || listed.Data[0].Slug != "acme" {
		t.Fatalf("initial project list: %s err=%v", rec.Body.String(), err)
	}
	// The granular project-lifecycle scope is sufficient on its own; it does
	// not need the legacy full-admin bundle.
	rec = jsonRequest(t, r, "GET", "/v1/projects/acme", granularToken, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("granular projects key reads its project: %d %s", rec.Code, bodyForLog(rec))
	}
	rec = jsonRequest(t, r, "GET", "/v1/projects/acme", readerToken, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("reader key reaches project administration: %d %s", rec.Code, bodyForLog(rec))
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

	// The creating project's key is still confined to its own project. The
	// newly minted second-app key is the credential that may administer it.
	for _, method := range []string{"GET", "PATCH", "DELETE"} {
		var body any
		if method == "PATCH" {
			body = map[string]any{"name": "Renamed"}
		}
		rec = jsonRequest(t, r, method, "/v1/projects/second-app", adminToken, body, nil)
		if rec.Code != http.StatusNotFound || apiKeyErrorCode(t, rec) != "not_found" {
			t.Fatalf("%s foreign project with acme key: %d %s", method, rec.Code, bodyForLog(rec))
		}
	}
	rec = jsonRequest(t, r, "GET", "/v1/projects/second-app", secondToken, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get project with its own key: %d", rec.Code)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/projects/second-app", secondToken, map[string]any{"name": "Renamed"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rename project with its own key: %d %s", rec.Code, bodyForLog(rec))
	}
	rec = jsonRequest(t, r, "GET", "/v1/projects/nope", adminToken, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown project: %d", rec.Code)
	}

	// A project key may explicitly delete its own project; the cascade then
	// revokes that key in the same transaction.
	rec = jsonRequest(t, r, "DELETE", "/v1/projects/second-app", secondToken, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete project: %d %s", rec.Code, bodyForLog(rec))
	}
	rec = jsonRequest(t, r, "GET", "/v1/projects", secondToken, nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("deleted project's key still works: %d", rec.Code)
	}
}

// Project routes authorize the target membership, not merely the workspace
// the session happens to act from: owner in one project must not parlay that
// scope into writes inside another project where the same account is only a
// viewer.
func TestSessionProjectOperationsRequireTargetAdminRole(t *testing.T) {
	d := deps(testdb.New(t))
	r := New(d)
	ctx := context.Background()

	proj, _, adminKey, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	boot, me, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody,
		map[string]string{"Authorization": "Bearer " + adminKey})
	if boot.Code != http.StatusCreated {
		t.Fatalf("bootstrap: %d %s", boot.Code, bodyForLog(boot))
	}
	cookie, csrf := sessionCookie(t, boot), csrfCookie(t, boot)
	userID := me["user"].(map[string]any)["id"].(string)
	shared, _, _, err := d.Store.CreateProject(ctx, "shared", "Shared", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.AddMembership(ctx, shared.ID, userID, "viewer"); err != nil {
		t.Fatal(err)
	}

	header := map[string]string{"Herald-Project": "acme"}
	rec, listed, _ := doSession(t, r, "GET", "/v1/projects", cookie, csrf, header)
	if rec.Code != http.StatusOK {
		t.Fatalf("list administered projects: %d %s", rec.Code, rec.Body)
	}
	for _, item := range listed["data"].([]any) {
		if item.(map[string]any)["slug"] == "shared" {
			t.Fatalf("project list includes a viewer membership: %v", listed["data"])
		}
	}
	rec, _, _ = doSession(t, r, "GET", "/v1/projects/acme", cookie, csrf, header)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner reads own project: %d %s", rec.Code, rec.Body)
	}
	for _, method := range []string{"GET", "PATCH", "DELETE"} {
		body := ""
		if method == "PATCH" {
			body = `{"name":"Taken over"}`
		}
		rec, _, eb := doSessionJSON(t, r, method, "/v1/projects/shared", cookie, csrf, body, header)
		if rec.Code != http.StatusForbidden || eb.Error.Code != "forbidden" {
			t.Fatalf("%s viewer-member project through owner workspace: %d %s", method, rec.Code, rec.Body)
		}
	}
	if proj.ID == shared.ID {
		t.Fatal("test setup reused the project id")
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

// A session whose membership disappeared after sign-in is provisioned a
// fresh personal workspace on its next project-scoped request. The old project
// stays closed to it, and the implicit workspace starts without an API key.
func TestSessionWithoutMembershipProvisionsPersonalProject(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	r := New(d)
	ctx := context.Background()

	proj, _, adminKey, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	boot, me, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody,
		map[string]string{"Authorization": "Bearer " + adminKey})
	if boot.Code != http.StatusCreated {
		t.Fatalf("bootstrap: %d %s", boot.Code, bodyForLog(boot))
	}
	cookie, csrf := sessionCookie(t, boot), csrfCookie(t, boot)
	userID := me["user"].(map[string]any)["id"].(string)
	if _, err := d.DB.Exec(ctx, `DELETE FROM project_memberships WHERE user_id = $1`, userID); err != nil {
		t.Fatal(err)
	}

	// No Herald-Project header: the only workspace is the personal one this
	// request provisions, so the ordinary project route resolves instead of
	// stranding the session on a 403.
	if rec, _, eb := doSession(t, r, "GET", "/v1/emails", cookie, csrf, nil); rec.Code != http.StatusOK || eb.Error.Code != "" {
		t.Fatalf("project route provisions personal workspace: %d %s", rec.Code, rec.Body)
	}
	rec, got, _ := doSession(t, r, "GET", "/v1/me", cookie, csrf, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("me after provisioning: %d %s", rec.Code, rec.Body)
	}
	projects, _ := got["projects"].([]any)
	if len(projects) != 1 {
		t.Fatalf("projects after provisioning: %v", got["projects"])
	}
	personal, _ := projects[0].(map[string]any)
	if personal["slug"] != "sam-ortiz" || personal["role"] != "owner" || personal["id"] == proj.ID {
		t.Fatalf("personal project after provisioning: %v", personal)
	}
	var keys int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM api_keys WHERE project_id = $1`, personal["id"]).Scan(&keys); err != nil || keys != 0 {
		t.Fatalf("personal project api keys=%d err=%v, want 0", keys, err)
	}

	// Instance-wide project operations are narrowed to the session's own
	// memberships: the removed project is neither listed nor mutable through
	// the personal workspace's owner scope.
	rec, listed, _ := doSession(t, r, "GET", "/v1/projects", cookie, csrf, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list projects after provisioning: %d %s", rec.Code, rec.Body)
	}
	list, _ := listed["data"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["slug"] != "sam-ortiz" {
		t.Fatalf("session project list exposes foreign projects: %v", listed["data"])
	}
	for _, method := range []string{"GET", "PATCH", "DELETE"} {
		body := ""
		if method == "PATCH" {
			body = `{"name":"Taken over"}`
		}
		rec, _, eb := doSessionJSON(t, r, method, "/v1/projects/acme", cookie, csrf, body, nil)
		if rec.Code != http.StatusNotFound || eb.Error.Code != "not_found" {
			t.Fatalf("%s removed project through instance route: %d %s", method, rec.Code, rec.Body)
		}
	}

	// Naming the removed project explicitly must not reopen it.
	if rec, _, eb := doSession(t, r, "GET", "/v1/emails", cookie, csrf, map[string]string{"Herald-Project": "acme"}); rec.Code != http.StatusNotFound || eb.Error.Code != "project_not_found" {
		t.Fatalf("removed project still opens: %d %s", rec.Code, rec.Body)
	}

	// Explicit creation remains available for an additional project, with its
	// first key returned once and the session creator as owner.
	rec, created, eb := doSessionJSON(t, r, "POST", "/v1/projects", cookie, csrf, `{"slug":"first-app","name":"First App"}`, nil)
	if rec.Code != http.StatusCreated || eb.Error.Code != "" {
		t.Fatalf("session creates additional project: %d %s", rec.Code, rec.Body)
	}
	project, _ := created["project"].(map[string]any)
	apiKey, _ := created["api_key"].(map[string]any)
	plain, _ := apiKey["key"].(string)
	if project["slug"] != "first-app" || !generatedKeyShape.MatchString(plain) {
		t.Fatalf("bad session project create response: %v", created)
	}
	rec, listed, _ = doSession(t, r, "GET", "/v1/projects", cookie, csrf, map[string]string{"Herald-Project": "sam-ortiz"})
	if rec.Code != http.StatusOK {
		t.Fatalf("list projects after explicit create: %d %s", rec.Code, rec.Body)
	}
	list, _ = listed["data"].([]any)
	if len(list) != 2 {
		t.Fatalf("session project list after explicit create: %v", listed["data"])
	}
	for _, item := range list {
		slug, _ := item.(map[string]any)["slug"].(string)
		if slug != "sam-ortiz" && slug != "first-app" {
			t.Fatalf("session project list exposes foreign project: %v", listed["data"])
		}
	}

	// The selected project is protected from deletion under the session's own
	// feet; selecting another member workspace makes the explicit delete legal.
	rec, _, eb = doSessionJSON(t, r, "DELETE", "/v1/projects/first-app", cookie, csrf, "", map[string]string{"Herald-Project": "first-app"})
	if rec.Code != http.StatusBadRequest || eb.Error.Code != "cannot_delete_current_project" {
		t.Fatalf("delete selected project: %d %s", rec.Code, rec.Body)
	}
	rec, _, eb = doSessionJSON(t, r, "DELETE", "/v1/projects/first-app", cookie, csrf, "", map[string]string{"Herald-Project": "sam-ortiz"})
	if rec.Code != http.StatusNoContent || eb.Error.Code != "" {
		t.Fatalf("delete project after switching workspace: %d %s", rec.Code, rec.Body)
	}
	rec, listed, _ = doSession(t, r, "GET", "/v1/projects", cookie, csrf, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list projects after delete: %d %s", rec.Code, rec.Body)
	}
	list, _ = listed["data"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["slug"] != "sam-ortiz" {
		t.Fatalf("session project list after delete: %v", listed["data"])
	}
}
