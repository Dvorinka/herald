package api

import (
	"encoding/json"
	"net/http"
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
