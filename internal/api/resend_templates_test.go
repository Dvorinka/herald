package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

type resendTemplateBody struct {
	Object           string  `json:"object"`
	ID               string  `json:"id"`
	CurrentVersionID string  `json:"current_version_id"`
	Name             string  `json:"name"`
	Status           string  `json:"status"`
	PublishedAt      string  `json:"published_at"`
	CreatedAt        string  `json:"created_at"`
	UpdatedAt        string  `json:"updated_at"`
	Subject          *string `json:"subject"`
	HTML             *string `json:"html"`
	Text             *string `json:"text"`
	HasUnpublished   bool    `json:"has_unpublished_versions"`
	Variables        []struct {
		Key  string `json:"key"`
		Type string `json:"type"`
	} `json:"variables"`
}

func TestResendTemplatesCRUDAndPublish(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/resend/templates", key, map[string]any{
		"name": "welcome", "subject": "Welcome {{name}}",
		"html": "<p>Hi {{name}}</p>", "text": "Hi {{name}}",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create template: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		Object string `json:"object"`
		ID     string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.Object != "template" || !strings.HasPrefix(created.ID, "tp_") {
		t.Fatalf("create response %q (%v)", rec.Body, err)
	}
	id := created.ID

	rec = jsonRequest(t, r, "GET", "/resend/templates/"+id, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get template: %d %s", rec.Code, rec.Body)
	}
	var got resendTemplateBody
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Object != "template" || got.ID != id || got.Name != "welcome" || got.Status != "published" ||
		got.PublishedAt == "" || got.Subject == nil || *got.Subject != "Welcome {{name}}" ||
		got.HTML == nil || *got.HTML != "<p>Hi {{name}}</p>" || got.Text == nil || *got.Text != "Hi {{name}}" ||
		got.HasUnpublished || got.CurrentVersionID == "" || len(got.Variables) != 1 || got.Variables[0].Key != "name" || got.Variables[0].Type != "string" {
		t.Fatalf("template read = %+v", got)
	}

	// A subject-less Resend template is allowed and reports subject null.
	rec = jsonRequest(t, r, "POST", "/resend/templates", key, map[string]any{
		"name": "no-subject", "html": "<p>Hello {{who}}</p>",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create without subject: %d %s", rec.Code, rec.Body)
	}
	noSubjectID := resendTemplateRefID(t, rec.Body.Bytes())
	rec = jsonRequest(t, r, "GET", "/resend/templates/"+noSubjectID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get no-subject: %d %s", rec.Code, rec.Body)
	}
	var noSubject resendTemplateBody
	if err := json.Unmarshal(rec.Body.Bytes(), &noSubject); err != nil || noSubject.Subject != nil || len(noSubject.Variables) != 1 || noSubject.Variables[0].Key != "who" || noSubject.Text != nil {
		t.Fatalf("no-subject template %+v err=%v", noSubject, err)
	}

	// Duplicate template name is a conflict.
	rec = jsonRequest(t, r, "POST", "/resend/templates", key, map[string]any{
		"name": "welcome", "html": "<p>again</p>",
	}, nil)
	if rec.Code != http.StatusConflict || resendErr(t, rec.Body.Bytes()).Name != "template_exists" {
		t.Fatalf("duplicate name: %d %s", rec.Code, rec.Body)
	}
	// Missing required fields and malformed placeholders are 400s.
	for _, body := range []map[string]any{
		{"name": "missing-html"},
		{"html": "<p>no name</p>"},
		{"name": "bad", "html": "<p>{{oops</p>"},
		{"name": "bad-subject", "html": "<p>x</p>", "subject": "two\nlines"},
	} {
		rec = jsonRequest(t, r, "POST", "/resend/templates", key, body, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid create %v: %d %s", body, rec.Code, rec.Body)
		}
	}

	// Name-only PATCH renames without adding a version.
	rec = jsonRequest(t, r, "PATCH", "/resend/templates/"+id, key, map[string]any{"name": "welcome-2"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rename: %d %s", rec.Code, rec.Body)
	}
	if rec = jsonRequest(t, r, "GET", "/v1/templates/"+id, key, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("native read after rename: %d %s", rec.Code, rec.Body)
	} else {
		var native struct {
			Name    string `json:"name"`
			Version int    `json:"version"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &native); err != nil || native.Name != "welcome-2" || native.Version != 1 {
			t.Fatalf("native after rename = %+v (%q)", native, rec.Body)
		}
	}

	// Content PATCH appends a version and updates inferred variables.
	rec = jsonRequest(t, r, "PATCH", "/resend/templates/"+id, key, map[string]any{
		"subject": "Hello {{name}}", "html": "<p>New {{name}} {{extra}}</p>", "text": "",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("update content: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/templates/"+id, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get updated template: %d %s", rec.Code, rec.Body)
	}
	var updated resendTemplateBody
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if len(updated.Variables) != 2 || updated.Variables[0].Key != "name" || updated.Variables[1].Key != "extra" || updated.Text != nil || updated.CurrentVersionID == got.CurrentVersionID {
		t.Fatalf("updated template = %+v", updated)
	}
	// Renaming onto another template's name conflicts.
	rec = jsonRequest(t, r, "PATCH", "/resend/templates/"+id, key, map[string]any{"name": "no-subject"}, nil)
	if rec.Code != http.StatusConflict || resendErr(t, rec.Body.Bytes()).Name != "template_exists" {
		t.Fatalf("conflicting rename: %d %s", rec.Code, rec.Body)
	}

	// Publish is an idempotent existence check.
	rec = jsonRequest(t, r, "POST", "/resend/templates/"+id+"/publish", key, nil, nil)
	if rec.Code != http.StatusOK || resendTemplateRefID(t, rec.Body.Bytes()) != id {
		t.Fatalf("publish: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/resend/templates/tp_missing/publish", key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("publish missing: %d %s", rec.Code, rec.Body)
	}

	// Duplicate copies the current content with a unique name; repeated
	// duplicates get numbered suffixes.
	rec = jsonRequest(t, r, "POST", "/resend/templates/"+id+"/duplicate", key, nil, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("duplicate: %d %s", rec.Code, rec.Body)
	}
	dupID := resendTemplateRefID(t, rec.Body.Bytes())
	rec = jsonRequest(t, r, "GET", "/resend/templates/"+dupID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get duplicate: %d %s", rec.Code, rec.Body)
	}
	var dup resendTemplateBody
	if err := json.Unmarshal(rec.Body.Bytes(), &dup); err != nil || dup.Name != "welcome-2 (copy)" || dup.HTML == nil || *dup.HTML != updated.HTMLValue() || dup.CurrentVersionID == updated.CurrentVersionID {
		t.Fatalf("duplicate = %+v (source %+v)", dup, updated)
	}
	rec = jsonRequest(t, r, "POST", "/resend/templates/"+id+"/duplicate", key, nil, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("second duplicate: %d %s", rec.Code, rec.Body)
	}
	dup2ID := resendTemplateRefID(t, rec.Body.Bytes())
	rec = jsonRequest(t, r, "GET", "/resend/templates/"+dup2ID, key, nil, nil)
	var dup2 resendTemplateBody
	if err := json.Unmarshal(rec.Body.Bytes(), &dup2); err != nil || dup2.Name != "welcome-2 (copy 2)" {
		t.Fatalf("second duplicate = %+v (%q)", dup2, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/resend/templates/tp_missing/duplicate", key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("duplicate missing: %d %s", rec.Code, rec.Body)
	}

	// List paginates newest-first with limit/after/before.
	rec = jsonRequest(t, r, "GET", "/resend/templates?limit=2", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	var page struct {
		Object  string `json:"object"`
		HasMore bool   `json:"has_more"`
		Data    []struct {
			ID          string  `json:"id"`
			Name        string  `json:"name"`
			Status      string  `json:"status"`
			Alias       *string `json:"alias"`
			PublishedAt string  `json:"published_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || page.Object != "list" || len(page.Data) != 2 || !page.HasMore || page.Data[0].ID != dup2ID || page.Data[1].ID != dupID || page.Data[0].Status != "published" || page.Data[0].PublishedAt == "" || page.Data[0].Alias != nil {
		t.Fatalf("list page = %+v err=%v", page, err)
	}
	rec = jsonRequest(t, r, "GET", "/resend/templates?limit=2&after="+page.Data[1].ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list after: %d %s", rec.Code, rec.Body)
	}
	var page2 struct {
		HasMore bool `json:"has_more"`
		Data    []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page2); err != nil || len(page2.Data) != 2 || page2.Data[0].ID != noSubjectID || page2.Data[1].ID != id || page2.HasMore {
		t.Fatalf("list after = %+v err=%v", page2, err)
	}
	rec = jsonRequest(t, r, "GET", "/resend/templates?after="+dupID+"&before="+dup2ID, key, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("both cursors: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/templates?after=tp_missing", key, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad cursor: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/templates?limit=101", key, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad limit: %d %s", rec.Code, rec.Body)
	}

	// Delete removes it and further reads are 404.
	rec = jsonRequest(t, r, "DELETE", "/resend/templates/"+dup2ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	var deleted struct {
		Object  string `json:"object"`
		ID      string `json:"id"`
		Deleted bool   `json:"deleted"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &deleted); err != nil || deleted.Object != "template" || deleted.ID != dup2ID || !deleted.Deleted {
		t.Fatalf("delete response %q", rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/templates/"+dup2ID, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "DELETE", "/resend/templates/"+dup2ID, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete gone: %d %s", rec.Code, rec.Body)
	}
}

// HTMLValue is a test helper so the duplicate assertion reads cleanly.
func (b resendTemplateBody) HTMLValue() string {
	if b.HTML == nil {
		return ""
	}
	return *b.HTML
}

func resendTemplateRefID(t *testing.T, body []byte) string {
	t.Helper()
	var ref struct {
		Object string `json:"object"`
		ID     string `json:"id"`
	}
	if err := json.Unmarshal(body, &ref); err != nil || ref.Object != "template" || ref.ID == "" {
		t.Fatalf("template ref %q (%v)", body, err)
	}
	return ref.ID
}

func TestResendTemplatesUnsupportedAndIsolation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	rec := jsonRequest(t, r, "POST", "/resend/templates", key, map[string]any{"name": "src", "html": "<p>x</p>"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("seed template: %d %s", rec.Code, rec.Body)
	}
	id := resendTemplateRefID(t, rec.Body.Bytes())

	unsupported := []map[string]any{
		{"alias": "welcome"},
		{"from": "Acme <a@example.com>"},
		{"reply_to": "r@example.com"},
		{"reply_to": []string{"r@example.com"}},
		{"variables": []map[string]any{{"key": "X", "type": "string"}}},
		{"react": map[string]any{"type": "div"}},
	}
	for _, field := range unsupported {
		create := map[string]any{"name": "bad", "html": "<p>x</p>"}
		patch := map[string]any{}
		for k, v := range field {
			create[k] = v
			patch[k] = v
		}
		rec = jsonRequest(t, r, "POST", "/resend/templates", key, create, nil)
		if rec.Code != http.StatusUnprocessableEntity || resendErr(t, rec.Body.Bytes()).Name != "unsupported_option" {
			t.Fatalf("create %v: %d %s", field, rec.Code, rec.Body)
		}
		rec = jsonRequest(t, r, "PATCH", "/resend/templates/"+id, key, patch, nil)
		if rec.Code != http.StatusUnprocessableEntity || resendErr(t, rec.Body.Bytes()).Name != "unsupported_option" {
			t.Fatalf("patch %v: %d %s", field, rec.Code, rec.Body)
		}
	}
	// Absent/default Resend-only values are accepted.
	rec = jsonRequest(t, r, "POST", "/resend/templates", key, map[string]any{
		"name": "defaults", "html": "<p>x</p>", "alias": "", "reply_to": nil, "variables": []any{},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("defaults create: %d %s", rec.Code, rec.Body)
	}
	// An empty PATCH body is a 400, and unknown ids are 404.
	rec = jsonRequest(t, r, "PATCH", "/resend/templates/"+id, key, map[string]any{}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty patch: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/resend/templates/tp_missing", key, map[string]any{"name": "x"}, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("patch missing: %d %s", rec.Code, rec.Body)
	}

	// Another project cannot read, update, duplicate, publish or delete it.
	_, _, otherKey, err := d.Store.CreateProject(context.Background(), "other-templates", "Other", []apikey.Scope{apikey.TemplatesRead, apikey.TemplatesWrite})
	if err != nil {
		t.Fatal(err)
	}
	for _, req := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/resend/templates/" + id, nil},
		{"PATCH", "/resend/templates/" + id, map[string]any{"name": "hacked"}},
		{"DELETE", "/resend/templates/" + id, nil},
		{"POST", "/resend/templates/" + id + "/publish", nil},
		{"POST", "/resend/templates/" + id + "/duplicate", nil},
	} {
		rec = jsonRequest(t, r, req.method, req.path, otherKey, req.body, nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("cross-project %s %s: %d %s", req.method, req.path, rec.Code, rec.Body)
		}
	}
	rec = jsonRequest(t, r, "GET", "/resend/templates", otherKey, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), id) {
		t.Fatalf("cross-project list: %d %s", rec.Code, rec.Body)
	}

	// A read-only key may read/list but not mutate.
	readProject, _, readKey, err := d.Store.CreateProject(context.Background(), "read-templates", "Read", []apikey.Scope{apikey.TemplatesRead})
	if err != nil {
		t.Fatal(err)
	}
	seeded, err := d.Store.CreateTemplate(context.Background(), readProject.ID, "readable", "Hi", nil, strPtr("body"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if rec = jsonRequest(t, r, "GET", "/resend/templates/"+seeded.ID, readKey, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("read-only get: %d %s", rec.Code, rec.Body)
	}
	if rec = jsonRequest(t, r, "GET", "/resend/templates", readKey, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("read-only list: %d %s", rec.Code, rec.Body)
	}
	for _, req := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/resend/templates", map[string]any{"name": "x", "html": "<p>x</p>"}},
		{"PATCH", "/resend/templates/" + seeded.ID, map[string]any{"name": "y"}},
		{"DELETE", "/resend/templates/" + seeded.ID, nil},
		{"POST", "/resend/templates/" + seeded.ID + "/publish", nil},
		{"POST", "/resend/templates/" + seeded.ID + "/duplicate", nil},
	} {
		rec = jsonRequest(t, r, req.method, req.path, readKey, req.body, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("read-only %s %s: %d %s", req.method, req.path, rec.Code, rec.Body)
		}
	}
	// Create via the Resend route then read through native /v1 and send.
	rec = jsonRequest(t, r, "POST", "/resend/templates", key, map[string]any{
		"name": "sendable", "subject": "Hi {{name}}", "html": "<p>Hello {{name}}</p>",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("sendable create: %d %s", rec.Code, rec.Body)
	}
	sendable := resendTemplateRefID(t, rec.Body.Bytes())
	rec = jsonRequest(t, r, "POST", "/resend/emails", key, map[string]any{
		"from": "a@example.com", "to": "b@example.com",
		"template": map[string]any{"id": sendable, "variables": map[string]any{"name": "Sam"}},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("send with resend template: %d %s", rec.Code, rec.Body)
	}
}
