package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestMJMLTemplateCreatePreviewSendAndUpdate(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	mjmlSrc := `<mjml><mj-head><mj-title>Welcome</mj-title></mj-head><mj-body>
		<mj-section><mj-column><mj-text font-size="18px">Hello {{name}}</mj-text>
		<mj-button href="{{url}}">Open</mj-button></mj-column></mj-section>
	</mj-body></mjml>`

	rec := jsonRequest(t, r, "POST", "/v1/templates", key, map[string]any{
		"name": "mjml-welcome", "subject": "Hi {{name}}", "format": "mjml", "html": mjmlSrc,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create mjml template: %d %s", rec.Code, rec.Body)
	}
	var created templateBody
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.ID == "" || created.Format != "mjml" {
		t.Fatalf("created mjml template %+v (%v)", created, err)
	}
	if strings.Join(created.Variables, ",") != "name,url" {
		t.Fatalf("variables = %v, want [name url]", created.Variables)
	}
	rec = jsonRequest(t, r, "GET", "/v1/templates/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), `"format":"mjml"`) || !contains(rec.Body.String(), `"variables":["name","url"]`) {
		t.Fatalf("get mjml template: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/templates/"+created.ID+"/versions", key, nil, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), `"format":"mjml"`) {
		t.Fatalf("versions: %d %s", rec.Code, rec.Body)
	}

	rec = jsonRequest(t, r, "POST", "/v1/templates/"+created.ID+"/preview", key, map[string]any{
		"variables": map[string]string{"name": "Ada", "url": "https://example.com/start"},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview mjml: %d %s", rec.Code, rec.Body)
	}
	var preview struct {
		HTML *string `json:"html"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil || preview.HTML == nil ||
		!strings.Contains(*preview.HTML, "<!doctype html>") || !strings.Contains(*preview.HTML, "Hello Ada") ||
		!strings.Contains(*preview.HTML, `href="https://example.com/start"`) || strings.Contains(*preview.HTML, "<mj-") {
		t.Fatalf("preview HTML %v raw %s", preview.HTML, rec.Body)
	}
	// Missing variable is still reported at preview time.
	rec = jsonRequest(t, r, "POST", "/v1/templates/"+created.ID+"/preview", key, map[string]any{
		"variables": map[string]string{"name": "Ada"},
	}, nil)
	if rec.Code != http.StatusBadRequest || !contains(rec.Body.String(), "missing_variables") {
		t.Fatalf("preview missing variable: %d %s", rec.Code, rec.Body)
	}

	// A send using the MJML template stores compiled HTML, not MJML source.
	rec = jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "sender@example.com", "to": []string{"ada@example.com"}, "subject": "Hi {{name}}",
		"template_id": created.ID, "variables": map[string]string{"name": "Ada", "url": "https://example.com/start"},
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send mjml template: %d %s", rec.Code, rec.Body)
	}
	emailID := sendResponseID(t, rec.Body.Bytes())
	rec = jsonRequest(t, r, "GET", "/v1/emails/"+emailID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get sent email: %d %s", rec.Code, rec.Body)
	}
	var em struct {
		HTML *string `json:"html"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &em); err != nil || em.HTML == nil ||
		!strings.Contains(*em.HTML, "Hello Ada") || !strings.Contains(*em.HTML, "https://example.com/start") || strings.Contains(*em.HTML, "<mjml") {
		t.Fatalf("sent mjml email html %v", em.HTML)
	}

	// Updating MJML appends a version; invalid MJML is rejected without one.
	rec = jsonRequest(t, r, "PATCH", "/v1/templates/"+created.ID, key, map[string]any{
		"html": `<mjml><mj-body><mj-section><mj-column><mj-text>Updated {{name}}</mj-text></mj-column></mj-section></mj-body></mjml>`,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("update mjml: %d %s", rec.Code, rec.Body)
	}
	var updated templateBody
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil || updated.Version != 2 || updated.Format != "mjml" {
		t.Fatalf("updated mjml %+v (%v)", updated, err)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/templates/"+created.ID, key, map[string]any{
		"html": `<mjml><mj-body><mj-section></mj-body></mjml>`,
	}, nil)
	if rec.Code != http.StatusBadRequest || !contains(rec.Body.String(), "invalid_mjml") {
		t.Fatalf("invalid mjml update: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/templates/"+created.ID+"/preview", key, map[string]any{
		"variables": map[string]string{"name": "Ada"},
	}, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), "Updated Ada") {
		t.Fatalf("preview after failed update: %d %s", rec.Code, rec.Body)
	}
	// Switching format back to html leaves plain HTML unmodified.
	rec = jsonRequest(t, r, "PATCH", "/v1/templates/"+created.ID, key, map[string]any{
		"format": "html", "html": "<p>Plain {{name}}</p>",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("switch to html: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/templates/"+created.ID+"/preview", key, map[string]any{
		"variables": map[string]string{"name": "Ada"},
	}, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil || rec.Code != http.StatusOK || preview.HTML == nil || *preview.HTML != "<p>Plain Ada</p>" {
		t.Fatalf("preview switched html: %d %s", rec.Code, rec.Body)
	}
}

func TestMJMLTemplateValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	for _, body := range []map[string]any{
		{"name": "bad", "subject": "Hi", "format": "mjml", "html": "<mjml><mj-body><mj-section></mjml>"},
		{"name": "bad2", "subject": "Hi", "format": "mjml"},
		{"name": "bad3", "subject": "Hi", "format": "mjml", "html": "<mjml><mj-body><mj-section><mj-column><mj-unknown>x</mj-unknown></mj-column></mj-section></mj-body></mjml>"},
		{"name": "bad4", "subject": "Hi", "format": "nope", "html": "<p>x</p>"},
		{"name": "bad5", "subject": "Hi", "format": "mjml", "html": "<mjml><mj-body><mj-section><mj-column><mj-text>x</mj-text></mj-column></mj-section></mj-body></mjml>", "blocks": []any{map[string]any{"type": "paragraph", "props": map[string]any{"text": "x"}}}},
	} {
		rec := jsonRequest(t, r, "POST", "/v1/templates", key, body, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid mjml create %v: %d %s", body, rec.Code, rec.Body)
		}
	}
	rec := jsonRequest(t, r, "POST", "/v1/templates", key, map[string]any{
		"name": "plain", "subject": "Hi", "html": "<p>Plain</p>",
	}, nil)
	if rec.Code != http.StatusCreated || !contains(rec.Body.String(), `"format":"html"`) {
		t.Fatalf("plain template: %d %s", rec.Code, rec.Body)
	}
	plainID := mustJSON[struct {
		ID string `json:"id"`
	}](t, rec.Body.Bytes()).ID
	rec = jsonRequest(t, r, "PATCH", "/v1/templates/"+plainID, key, map[string]any{"format": "mjml"}, nil)
	if rec.Code != http.StatusBadRequest || !contains(rec.Body.String(), "invalid_mjml") {
		t.Fatalf("switch plain to mjml without source: %d %s", rec.Code, rec.Body)
	}
}
