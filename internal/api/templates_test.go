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

type templateBody struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Version   int             `json:"version"`
	Subject   string          `json:"subject"`
	Format    string          `json:"format"`
	HTML      *string         `json:"html"`
	Text      *string         `json:"text"`
	Blocks    json.RawMessage `json:"blocks"`
	Variables []string        `json:"variables"`
}

func blockTypes(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	if string(raw) == "null" {
		return nil
	}
	var items []struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatalf("blocks %s are not a block array: %v", raw, err)
	}
	out := []string{}
	for _, it := range items {
		out = append(out, it.Type)
	}
	return out
}

func createTemplateViaAPI(t *testing.T, r http.Handler, key string, body map[string]any) templateBody {
	t.Helper()
	rec := jsonRequest(t, r, "POST", "/v1/templates", key, body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create template: %d %s", rec.Code, rec.Body)
	}
	var out templateBody
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.ID == "" {
		t.Fatalf("bad create response %q err=%v", rec.Body, err)
	}
	return out
}

func TestTemplateCRUDAndVersioning(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	tmpl := createTemplateViaAPI(t, r, key, map[string]any{
		"name": "invoice", "subject": "Invoice {{number}}",
		"html": "<p>Hi {{name}}</p>", "text": "Hi {{name}}",
	})
	if tmpl.Version != 1 || !strings.HasPrefix(tmpl.ID, "tp_") {
		t.Fatalf("created = %+v, want tp_ id at version 1", tmpl)
	}
	if len(tmpl.Variables) != 2 || tmpl.Variables[0] != "number" || tmpl.Variables[1] != "name" {
		t.Fatalf("variables = %v, want [number name]", tmpl.Variables)
	}

	dup := jsonRequest(t, r, "POST", "/v1/templates", key, map[string]any{
		"name": "invoice", "subject": "Again", "text": "x",
	}, nil)
	if dup.Code != http.StatusConflict {
		t.Fatalf("duplicate name: %d %s, want 409", dup.Code, dup.Body)
	}
	bad := jsonRequest(t, r, "POST", "/v1/templates", key, map[string]any{
		"name": "broken", "subject": "Hi {{name}", "text": "x",
	}, nil)
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "invalid_template") {
		t.Fatalf("malformed template: %d %s, want 400 invalid_template", bad.Code, bad.Body)
	}
	nobody := jsonRequest(t, r, "POST", "/v1/templates", key, map[string]any{
		"name": "empty", "subject": "Hi",
	}, nil)
	if nobody.Code != http.StatusBadRequest {
		t.Fatalf("template without body: %d %s, want 400", nobody.Code, nobody.Body)
	}

	rec := jsonRequest(t, r, "PATCH", "/v1/templates/"+tmpl.ID, key, map[string]any{
		"subject": "Invoice {{number}} (v2)",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body)
	}
	var v2 templateBody
	if err := json.Unmarshal(rec.Body.Bytes(), &v2); err != nil || v2.Version != 2 || v2.HTML == nil {
		t.Fatalf("patched = %+v err=%v, want version 2 with inherited html", v2, err)
	}

	rec = jsonRequest(t, r, "GET", "/v1/templates/"+tmpl.ID+"/versions", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("versions: %d %s", rec.Code, rec.Body)
	}
	var versions struct {
		Data       []templateBody `json:"data"`
		NextCursor *string        `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &versions); err != nil || len(versions.Data) != 2 || versions.Data[0].Version != 2 || versions.Data[1].Version != 1 || versions.NextCursor != nil {
		t.Fatalf("versions = %+v err=%v, want [2 1] next_cursor null", versions.Data, err)
	}

	// Versions page newest-first; a bad cursor is a 400, not a silent page.
	rec = jsonRequest(t, r, "GET", "/v1/templates/"+tmpl.ID+"/versions?limit=1", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("versions page1: %d %s", rec.Code, rec.Body)
	}
	var page1 struct {
		Data       []templateBody `json:"data"`
		NextCursor *string        `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page1); err != nil || len(page1.Data) != 1 || page1.Data[0].Version != 2 || page1.NextCursor == nil || *page1.NextCursor != "2" {
		t.Fatalf("page1 = %+v err=%v, want [2] cursor 2", page1.Data, err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/templates/"+tmpl.ID+"/versions?limit=1&cursor=2", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("versions page2: %d %s", rec.Code, rec.Body)
	}
	var page2 struct {
		Data       []templateBody `json:"data"`
		NextCursor *string        `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page2); err != nil || len(page2.Data) != 1 || page2.Data[0].Version != 1 || page2.NextCursor != nil {
		t.Fatalf("page2 = %+v err=%v, want [1] next_cursor null", page2.Data, err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/templates/"+tmpl.ID+"/versions?cursor=99", key, nil, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_cursor") {
		t.Fatalf("bad cursor: %d %s, want 400 invalid_cursor", rec.Code, rec.Body)
	}

	del := jsonRequest(t, r, "DELETE", "/v1/templates/"+tmpl.ID, key, nil, nil)
	if del.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", del.Code, del.Body)
	}
	gone := jsonRequest(t, r, "GET", "/v1/templates/"+tmpl.ID, key, nil, nil)
	if gone.Code != http.StatusNotFound {
		t.Fatalf("get deleted: %d %s, want 404", gone.Code, gone.Body)
	}
}

func TestTemplateBlocksRoundTripAndValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	heading := map[string]any{"type": "heading", "props": map[string]any{"text": "Hi {{name}}", "level": 1, "align": "left"}}
	tmpl := createTemplateViaAPI(t, r, key, map[string]any{
		"name": "blocks", "subject": "Hi {{name}}", "html": "<h1>Hi</h1>", "blocks": []any{heading},
	})
	if got := blockTypes(t, tmpl.Blocks); len(got) != 1 || got[0] != "heading" {
		t.Fatalf("created blocks = %s, want one heading", tmpl.Blocks)
	}
	plain := createTemplateViaAPI(t, r, key, map[string]any{
		"name": "plain", "subject": "Hi", "text": "body",
	})
	if string(plain.Blocks) != "null" {
		t.Fatalf("plain blocks = %s, want null (back-compat)", plain.Blocks)
	}

	// Validation matrix: every malformed shape is a 400 invalid_blocks and
	// stores nothing.
	tooMany := make([]any, 201)
	for i := range tooMany {
		tooMany[i] = heading
	}
	badBlocks := []struct {
		name  string
		value any
	}{
		{"not an array", map[string]any{"type": "heading"}},
		{"entry not an object", []any{"heading"}},
		{"missing type", []any{map[string]any{"props": map[string]any{}}}},
		{"unknown type", []any{map[string]any{"type": "video", "props": map[string]any{}}}},
		{"props not an object", []any{map[string]any{"type": "heading", "props": "text"}}},
		{"text not a string", []any{map[string]any{"type": "heading", "props": map[string]any{"text": 3}}}},
		{"bad level", []any{map[string]any{"type": "heading", "props": map[string]any{"level": 3}}}},
		{"bad align", []any{map[string]any{"type": "heading", "props": map[string]any{"align": "middle"}}}},
		{"height too small", []any{map[string]any{"type": "spacer", "props": map[string]any{"height": 7}}}},
		{"height fractional", []any{map[string]any{"type": "spacer", "props": map[string]any{"height": 24.5}}}},
		{"unknown prop", []any{map[string]any{"type": "heading", "props": map[string]any{"colour": "red"}}}},
		{"unknown entry key", []any{map[string]any{"type": "heading", "props": map[string]any{}, "id": "x"}}},
		{"too many blocks", tooMany},
		{"too large", []any{map[string]any{"type": "paragraph", "props": map[string]any{"text": strings.Repeat("x", 300<<10)}}}},
	}
	for _, tc := range badBlocks {
		rec := jsonRequest(t, r, "POST", "/v1/templates", key, map[string]any{
			"name": "bad", "subject": "Hi", "text": "x", "blocks": tc.value,
		}, nil)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_blocks") {
			t.Errorf("%s: %d %s, want 400 invalid_blocks", tc.name, rec.Code, rec.Body)
		}
	}

	// Omitted blocks keep the current blocks (subject-only patch, v2 flush).
	rec := jsonRequest(t, r, "PATCH", "/v1/templates/"+tmpl.ID, key, map[string]any{"subject": "Hi again"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("subject patch: %d %s", rec.Code, rec.Body)
	}
	var v2 templateBody
	if err := json.Unmarshal(rec.Body.Bytes(), &v2); err != nil || v2.Version != 2 || len(blockTypes(t, v2.Blocks)) != 1 {
		t.Fatalf("v2 = %+v err=%v, want version 2 with kept blocks", v2, err)
	}

	// The Code-mode save path: an html edit with blocks:null clears blocks so
	// they cannot resurrect (v3); v1/v2 snapshots keep theirs.
	rec = jsonRequest(t, r, "PATCH", "/v1/templates/"+tmpl.ID, key, map[string]any{
		"html": "<p>hand edited</p>", "blocks": nil,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("code patch: %d %s", rec.Code, rec.Body)
	}
	var v3 templateBody
	if err := json.Unmarshal(rec.Body.Bytes(), &v3); err != nil || v3.Version != 3 || string(v3.Blocks) != "null" {
		t.Fatalf("v3 = %+v err=%v, want version 3 with blocks null", v3, err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/templates/"+tmpl.ID+"/versions", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("versions: %d %s", rec.Code, rec.Body)
	}
	var versions struct {
		Data []templateBody `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &versions); err != nil || len(versions.Data) != 3 {
		t.Fatalf("versions = %+v err=%v, want 3 versions", versions.Data, err)
	}
	if string(versions.Data[0].Blocks) != "null" || len(blockTypes(t, versions.Data[2].Blocks)) != 1 {
		t.Fatalf("version blocks = %s (v%d) / %s (v%d), want v3 null and v1 snapshot kept",
			versions.Data[0].Blocks, versions.Data[0].Version, versions.Data[2].Blocks, versions.Data[2].Version)
	}

	// A blocks-only patch sets blocks again on a new version.
	rec = jsonRequest(t, r, "PATCH", "/v1/templates/"+tmpl.ID, key, map[string]any{
		"blocks": []any{map[string]any{"type": "divider", "props": map[string]any{}}},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("blocks patch: %d %s", rec.Code, rec.Body)
	}
	var v4 templateBody
	if err := json.Unmarshal(rec.Body.Bytes(), &v4); err != nil || v4.Version != 4 || len(blockTypes(t, v4.Blocks)) != 1 {
		t.Fatalf("v4 = %+v err=%v, want version 4 with the divider block", v4, err)
	}

	// An invalid update appends nothing.
	rec = jsonRequest(t, r, "PATCH", "/v1/templates/"+tmpl.ID, key, map[string]any{
		"blocks": []any{map[string]any{"type": "nope"}},
	}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_blocks") {
		t.Fatalf("bad blocks patch: %d %s, want 400 invalid_blocks", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/templates/"+tmpl.ID, key, nil, nil)
	var cur templateBody
	if err := json.Unmarshal(rec.Body.Bytes(), &cur); err != nil || cur.Version != 4 {
		t.Fatalf("current after bad patch = %+v err=%v, want still version 4", cur, err)
	}
}

func TestTemplateScopes(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	p, _, adminKey, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	ensureTestDomain(t, d, p.ID, "example.com")
	_, readKey, err := d.Store.CreateAPIKey(ctx, p.ID, "reader", []apikey.Scope{apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	_, sendKey, err := d.Store.CreateAPIKey(ctx, p.ID, "sender", []apikey.Scope{apikey.Send}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	tmpl := createTemplateViaAPI(t, r, adminKey, map[string]any{
		"name": "welcome", "subject": "Hi {{name}}", "text": "Welcome {{name}}",
	})

	if rec := jsonRequest(t, r, "POST", "/v1/templates", readKey, map[string]any{
		"name": "nope", "subject": "Hi", "text": "x",
	}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("create with read key: %d %s, want 403", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/templates", readKey, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("list with read key: %d %s, want 200", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/templates/"+tmpl.ID+"/preview", readKey, map[string]any{
		"variables": map[string]string{"name": "Ada"},
	}, nil); rec.Code != http.StatusOK {
		t.Fatalf("preview with read key: %d %s, want 200", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/templates/"+tmpl.ID+"/test-send", readKey, map[string]any{
		"from": "a@example.com", "to": []string{"b@example.com"},
		"variables": map[string]string{"name": "Ada"},
	}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("test-send with read key: %d %s, want 403", rec.Code, rec.Body)
	}
	// A send-only key can send with a template; it never manages templates.
	send := jsonRequest(t, r, "POST", "/v1/emails", sendKey, map[string]any{
		"from": "a@example.com", "to": []string{"b@example.com"},
		"template_id": tmpl.ID, "variables": map[string]string{"name": "Ada"},
	}, nil)
	if send.Code != http.StatusAccepted {
		t.Fatalf("send with template by send key: %d %s, want 202", send.Code, send.Body)
	}
}

func TestTemplatePreview(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	tmpl := createTemplateViaAPI(t, r, key, map[string]any{
		"name": "greet", "subject": "Hi {{name}}",
		"html": "<p>{{name}} {{{name}}}</p>", "text": "Hi {{name}}",
	})

	missing := jsonRequest(t, r, "POST", "/v1/templates/"+tmpl.ID+"/preview", key, map[string]any{}, nil)
	if missing.Code != http.StatusBadRequest || !strings.Contains(missing.Body.String(), "missing_variables") {
		t.Fatalf("preview without variables: %d %s, want 400 missing_variables", missing.Code, missing.Body)
	}

	rec := jsonRequest(t, r, "POST", "/v1/templates/"+tmpl.ID+"/preview", key, map[string]any{
		"variables": map[string]string{"name": "<Ada>"},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Subject string  `json:"subject"`
		HTML    *string `json:"html"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Subject != "Hi <Ada>" || out.HTML == nil || *out.HTML != "<p>&lt;Ada&gt; <Ada></p>" {
		t.Fatalf("preview = %+v, want escaped double/raw triple in html", out)
	}

	// Preview creates no email.
	var count int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM emails`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("emails after preview = %d, want 0", count)
	}
}

func TestSendWithTemplate(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	tmpl := createTemplateViaAPI(t, r, key, map[string]any{
		"name": "invoice", "subject": "Invoice {{number}}",
		"html": "<p>Hi {{name}}</p>", "text": "Hi {{name}}, invoice {{number}}",
	})

	rec := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "billing@example.com", "to": []string{"customer@example.com"},
		"template_id": tmpl.ID,
		"variables":   map[string]string{"number": "42", "name": "Ada"},
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("template send: %d %s", rec.Code, rec.Body)
	}
	var sent struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil {
		t.Fatal(err)
	}
	got := jsonRequest(t, r, "GET", "/v1/emails/"+sent.ID, key, nil, nil)
	if got.Code != http.StatusOK {
		t.Fatalf("get email: %d %s", got.Code, got.Body)
	}
	var email struct {
		Subject         string            `json:"subject"`
		Text            *string           `json:"text"`
		TemplateID      *string           `json:"template_id"`
		TemplateVersion *int              `json:"template_version"`
		Variables       map[string]string `json:"variables"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &email); err != nil {
		t.Fatal(err)
	}
	if email.Subject != "Invoice 42" || email.Text == nil || *email.Text != "Hi Ada, invoice 42" {
		t.Fatalf("email = %+v, want rendered subject/text", email)
	}
	if email.TemplateID == nil || *email.TemplateID != tmpl.ID || email.TemplateVersion == nil || *email.TemplateVersion != 1 {
		t.Fatalf("template snapshot = %v/%v, want %s/1", email.TemplateID, email.TemplateVersion, tmpl.ID)
	}
	if email.Variables["name"] != "Ada" || email.Variables["number"] != "42" {
		t.Fatalf("variables = %v", email.Variables)
	}

	cases := []struct {
		name string
		body map[string]any
		code int
	}{
		{"missing variable", map[string]any{
			"from": "a@example.com", "to": []string{"b@example.com"},
			"template_id": tmpl.ID, "variables": map[string]string{"number": "1"},
		}, http.StatusBadRequest},
		{"unknown template", map[string]any{
			"from": "a@example.com", "to": []string{"b@example.com"},
			"template_id": "tp_unknown", "variables": map[string]string{},
		}, http.StatusNotFound},
		{"template plus html", map[string]any{
			"from": "a@example.com", "to": []string{"b@example.com"},
			"template_id": tmpl.ID, "html": "<p>x</p>",
			"variables": map[string]string{"number": "1", "name": "x"},
		}, http.StatusBadRequest},
		{"variables without template", map[string]any{
			"from": "a@example.com", "to": []string{"b@example.com"}, "subject": "Hi", "text": "x",
			"variables": map[string]string{"number": "1"},
		}, http.StatusBadRequest},
		{"unknown version", map[string]any{
			"from": "a@example.com", "to": []string{"b@example.com"},
			"template_id": tmpl.ID, "template_version": 9,
			"variables": map[string]string{"number": "1", "name": "x"},
		}, http.StatusNotFound},
		{"newline smuggled by variable", map[string]any{
			"from": "a@example.com", "to": []string{"b@example.com"},
			"template_id": tmpl.ID,
			"variables":   map[string]string{"number": "1\r\nInjected: yes", "name": "x"},
		}, http.StatusBadRequest},
	}
	for _, tc := range cases {
		rec := jsonRequest(t, r, "POST", "/v1/emails", key, tc.body, nil)
		if rec.Code != tc.code {
			t.Errorf("%s: %d %s, want %d", tc.name, rec.Code, rec.Body, tc.code)
		}
	}
}

func TestSendWithTemplateVersionPinAndSubjectOverride(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	tmpl := createTemplateViaAPI(t, r, key, map[string]any{
		"name": "notice", "subject": "Old {{thing}}", "text": "old body",
	})
	if rec := jsonRequest(t, r, "PATCH", "/v1/templates/"+tmpl.ID, key, map[string]any{
		"subject": "New {{thing}}", "text": "new body",
	}, nil); rec.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body)
	}

	// Pinned v1 with a caller subject override rendered from variables.
	rec := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "a@example.com", "to": []string{"b@example.com"},
		"template_id": tmpl.ID, "template_version": 1,
		"subject":   "Custom {{thing}}",
		"variables": map[string]string{"thing": "X"},
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("pinned send: %d %s", rec.Code, rec.Body)
	}
	var sent struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil {
		t.Fatal(err)
	}
	got := jsonRequest(t, r, "GET", "/v1/emails/"+sent.ID, key, nil, nil)
	var email struct {
		Subject         string  `json:"subject"`
		Text            *string `json:"text"`
		TemplateVersion *int    `json:"template_version"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &email); err != nil {
		t.Fatal(err)
	}
	if email.Subject != "Custom X" || email.Text == nil || *email.Text != "old body" || email.TemplateVersion == nil || *email.TemplateVersion != 1 {
		t.Fatalf("email = %+v, want override subject, v1 body, version 1", email)
	}
}

func TestTemplateTestSendAndIdempotentReplay(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	tmpl := createTemplateViaAPI(t, r, key, map[string]any{
		"name": "welcome", "subject": "Hi {{name}}", "text": "Welcome {{name}}",
	})

	rec := jsonRequest(t, r, "POST", "/v1/templates/"+tmpl.ID+"/test-send", key, map[string]any{
		"from": "a@example.com", "to": []string{"b@example.com"},
		"variables": map[string]string{"name": "Ada"},
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("test-send: %d %s", rec.Code, rec.Body)
	}
	var sent struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil {
		t.Fatal(err)
	}
	got := jsonRequest(t, r, "GET", "/v1/emails/"+sent.ID, key, nil, nil)
	if !strings.Contains(got.Body.String(), "Welcome Ada") {
		t.Fatalf("test-send email = %s, want rendered body", got.Body)
	}

	// Idempotent template sends replay even after the template is deleted:
	// the hash check runs on client fields before template resolution.
	payload := map[string]any{
		"from": "a@example.com", "to": []string{"b@example.com"},
		"template_id": tmpl.ID, "variables": map[string]string{"name": "Ada"},
	}
	first := jsonRequest(t, r, "POST", "/v1/emails", key, payload, map[string]string{"Idempotency-Key": "welcome-1"})
	if first.Code != http.StatusAccepted {
		t.Fatalf("first send: %d %s", first.Code, first.Body)
	}
	if rec := jsonRequest(t, r, "DELETE", "/v1/templates/"+tmpl.ID, key, nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete template: %d %s", rec.Code, rec.Body)
	}
	second := jsonRequest(t, r, "POST", "/v1/emails", key, payload, map[string]string{"Idempotency-Key": "welcome-1"})
	if second.Code != http.StatusOK {
		t.Fatalf("replay after delete: %d %s, want 200 with the original", second.Code, second.Body)
	}
	var a, b struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(first.Body.Bytes(), &a)
	_ = json.Unmarshal(second.Body.Bytes(), &b)
	if a.ID == "" || a.ID != b.ID {
		t.Fatalf("replay ids %q and %q, want same", a.ID, b.ID)
	}
	// ...but a fresh send against the deleted template is a 404.
	fresh := jsonRequest(t, r, "POST", "/v1/emails", key, payload, nil)
	if fresh.Code != http.StatusNotFound {
		t.Fatalf("fresh send to deleted template: %d %s, want 404", fresh.Code, fresh.Body)
	}
}
