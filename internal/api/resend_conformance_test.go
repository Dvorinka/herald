package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/testdb"
)

func routeRe(pattern string) *regexp.Regexp {
	parts := strings.Split(pattern, "/")
	for i, p := range parts {
		if strings.HasPrefix(p, ":") {
			parts[i] = `[^/]+`
		} else {
			parts[i] = regexp.QuoteMeta(p)
		}
	}
	return regexp.MustCompile("^" + strings.Join(parts, "/") + "$")
}

// TestResendConformance walks every registered /resend/* operation with
// Resend's documented JSON shapes and asserts the compatibility envelope,
// including that no route in the surface is left unexercised.
func TestResendConformance(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	d.LookupTXT = missingTXT
	guard, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	d.WebhookGuard = guard
	proj, _, key, err := d.Store.CreateProject(ctx, "resend-conformance", "Resend Conformance", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	pub := "public-key"
	dom, err := d.Store.CreateDomain(ctx, proj.ID, "example.com", nil, nil, nil, []byte("sealed"), &pub)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.MarkDomainChecked(ctx, dom.ID, "verified"); err != nil {
		t.Fatal(err)
	}
	r := New(d)
	routes := r.Routes()
	res := map[string]*regexp.Regexp{}
	for _, rt := range routes {
		if strings.HasPrefix(rt.Path, "/resend/") {
			res[rt.Method+" "+rt.Path] = routeRe(rt.Path)
		}
	}
	called := map[string]bool{}
	call := func(method, path, token string, body any) *httptest.ResponseRecorder {
		t.Helper()
		clean := path
		if i := strings.IndexByte(clean, '?'); i >= 0 {
			clean = clean[:i]
		}
		for k, re := range res {
			if strings.HasPrefix(k, method+" ") && re.MatchString(clean) {
				called[k] = true
			}
		}
		return jsonRequest(t, r, method, path, token, body, nil)
	}
	expect := func(rec *httptest.ResponseRecorder, code int, wantObject string) map[string]any {
		t.Helper()
		if rec.Code != code {
			t.Fatalf("want %d, got %d: %s", code, rec.Code, rec.Body)
		}
		var v map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatalf("not JSON: %s (%v)", rec.Body, err)
		}
		if wantObject != "" && v["object"] != wantObject {
			t.Fatalf("object %v, want %q: %s", v["object"], wantObject, rec.Body)
		}
		return v
	}
	refID := func(rec *httptest.ResponseRecorder, code int, object string) string {
		t.Helper()
		v := expect(rec, code, object)
		id, _ := v["id"].(string)
		if id == "" {
			t.Fatalf("missing id: %s", rec.Body)
		}
		return id
	}

	// Auth and error envelopes: 401 without a key, Resend shape.
	rec := jsonRequest(t, r, "GET", "/resend/emails", "", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated: %d %s", rec.Code, rec.Body)
	}
	if e := resendErr(t, rec.Body.Bytes()); e.StatusCode != 401 || e.Name == "" || e.Message == "" {
		t.Fatalf("unauth envelope: %+v", e)
	}

	// Emails: send (scheduled), list, get, reschedule, cancel, batch.
	future := func(h int) string { return time.Now().Add(time.Duration(h) * time.Hour).UTC().Format(time.RFC3339) }
	rec = call("POST", "/resend/emails", key, map[string]any{
		"from": "news@example.com", "to": "rcpt@example.com", "subject": "Scheduled",
		"html": "<p>Hi</p>", "text": "Hi", "scheduled_at": future(3),
	})
	schedEmail := refID(rec, http.StatusOK, "")
	rec = call("GET", "/resend/emails?limit=1", key, nil)
	expect(rec, http.StatusOK, "list")
	rec = call("GET", "/resend/emails/"+schedEmail, key, nil)
	expect(rec, http.StatusOK, "email")
	rec = call("PATCH", "/resend/emails/"+schedEmail, key, map[string]any{"scheduled_at": future(4)})
	expect(rec, http.StatusOK, "email")
	rec = call("POST", "/resend/emails/"+schedEmail+"/cancel", key, nil)
	expect(rec, http.StatusOK, "email")
	rec = call("POST", "/resend/emails/batch", key, []map[string]any{{
		"from": "news@example.com", "to": "rcpt@example.com", "subject": "Batch", "text": "Batch body",
	}})
	batch := expect(rec, http.StatusOK, "")
	if data, _ := batch["data"].([]any); len(data) != 1 {
		t.Fatalf("batch response: %s", rec.Body)
	}

	// Emails receiving: seed one inbound message with an attachment.
	raw := []byte("From: sender@example.com\r\nTo: rcpt@example.com\r\nSubject: Inbound\r\nMessage-ID: <conf@example.com>\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=\"b\"\r\n\r\n" +
		"--b\r\nContent-Type: text/plain\r\n\r\nhello inbound\r\n" +
		"--b\r\nContent-Type: text/plain; name=\"note.txt\"\r\nContent-Disposition: attachment; filename=\"note.txt\"\r\n\r\nnote bytes\r\n--b--\r\n")
	inboundID := pushInboundRaw(t, r, key, raw, "rcpt@example.com")
	rec = call("GET", "/resend/emails/receiving?limit=1", key, nil)
	expect(rec, http.StatusOK, "list")
	rec = call("GET", "/resend/emails/receiving/"+inboundID, key, nil)
	expect(rec, http.StatusOK, "email")
	rec = call("GET", "/resend/emails/receiving/"+inboundID+"/attachments", key, nil)
	attList := expect(rec, http.StatusOK, "list")
	attItems, _ := attList["data"].([]any)
	if len(attItems) != 1 {
		t.Fatalf("attachments: %s", rec.Body)
	}
	attItem, _ := attItems[0].(map[string]any)
	attID, _ := attItem["id"].(string)
	rec = call("GET", "/resend/emails/receiving/"+inboundID+"/attachments/"+attID, key, nil)
	expect(rec, http.StatusOK, "attachment")

	// Domains: create, list, get, patch, verify, delete.
	rec = call("POST", "/resend/domains", key, map[string]any{"name": "conformance.example.com"})
	domID := refID(rec, http.StatusCreated, "domain")
	rec = call("GET", "/resend/domains", key, nil)
	expect(rec, http.StatusOK, "list")
	rec = call("GET", "/resend/domains/"+domID, key, nil)
	expect(rec, http.StatusOK, "domain")
	rec = call("PATCH", "/resend/domains/"+domID, key, map[string]any{"capabilities": map[string]string{"sending": "disabled"}})
	expect(rec, http.StatusOK, "domain")
	rec = call("POST", "/resend/domains/"+domID+"/verify", key, nil)
	expect(rec, http.StatusOK, "domain")
	rec = call("DELETE", "/resend/domains/"+domID, key, nil)
	expect(rec, http.StatusOK, "domain")

	// Templates: create, list, get, patch, publish, duplicate, delete.
	rec = call("POST", "/resend/templates", key, map[string]any{
		"name": "conformance", "subject": "Hi {{name}}", "html": "<p>Hi {{name}}</p>",
	})
	tplID := refID(rec, http.StatusCreated, "template")
	rec = call("GET", "/resend/templates?limit=1", key, nil)
	expect(rec, http.StatusOK, "list")
	rec = call("GET", "/resend/templates/"+tplID, key, nil)
	expect(rec, http.StatusOK, "template")
	rec = call("PATCH", "/resend/templates/"+tplID, key, map[string]any{"text": "Hi {{name}}"})
	expect(rec, http.StatusOK, "template")
	rec = call("POST", "/resend/templates/"+tplID+"/publish", key, nil)
	expect(rec, http.StatusOK, "template")
	rec = call("POST", "/resend/templates/"+tplID+"/duplicate", key, nil)
	dupID := refID(rec, http.StatusCreated, "template")
	rec = call("DELETE", "/resend/templates/"+dupID, key, nil)
	expect(rec, http.StatusOK, "template")

	// Audiences and audience contacts.
	rec = call("POST", "/resend/audiences", key, map[string]any{"name": "Conformance audience"})
	audID := refID(rec, http.StatusCreated, "audience")
	rec = call("GET", "/resend/audiences", key, nil)
	expect(rec, http.StatusOK, "list")
	rec = call("GET", "/resend/audiences/"+audID, key, nil)
	expect(rec, http.StatusOK, "audience")
	rec = call("PATCH", "/resend/audiences/"+audID, key, map[string]any{"name": "Conformance audience 2"})
	expect(rec, http.StatusOK, "audience")
	rec = call("POST", "/resend/audiences/"+audID+"/contacts", key, map[string]any{
		"email": "audience@example.com", "first_name": "Aud",
	})
	audContactID := refID(rec, http.StatusCreated, "contact")
	rec = call("GET", "/resend/audiences/"+audID+"/contacts", key, nil)
	expect(rec, http.StatusOK, "list")
	rec = call("GET", "/resend/audiences/"+audID+"/contacts/"+audContactID, key, nil)
	expect(rec, http.StatusOK, "contact")
	rec = call("PATCH", "/resend/audiences/"+audID+"/contacts/"+audContactID, key, map[string]any{"unsubscribed": true})
	expect(rec, http.StatusOK, "contact")
	rec = call("DELETE", "/resend/audiences/"+audID+"/contacts/"+audContactID, key, nil)
	expect(rec, http.StatusOK, "contact")

	// Contacts CRUD.
	rec = call("POST", "/resend/contacts", key, map[string]any{
		"email": "conformance@example.com", "first_name": "Conf",
		"properties": map[string]any{"tier": "gold"},
		"topics":     []map[string]any{{"id": audID, "subscription": "opt_in"}},
	})
	contactID := refID(rec, http.StatusCreated, "contact")
	rec = call("GET", "/resend/contacts?limit=1", key, nil)
	expect(rec, http.StatusOK, "list")
	rec = call("GET", "/resend/contacts/"+contactID, key, nil)
	expect(rec, http.StatusOK, "contact")
	rec = call("PATCH", "/resend/contacts/"+contactID, key, map[string]any{"unsubscribed": true, "properties": map[string]any{"tier": nil}})
	expect(rec, http.StatusOK, "contact")
	rec = call("DELETE", "/resend/contacts/"+contactID, key, nil)
	expect(rec, http.StatusOK, "contact")

	// Broadcasts: create, list, get, patch, send, create+delete.
	rec = call("POST", "/resend/broadcasts", key, map[string]any{
		"segment_id": audID, "from": "news@example.com", "subject": "Hi {{name}}",
		"html": "<p>Hello {{name}}</p>", "name": "Conformance",
	})
	bcID := refID(rec, http.StatusCreated, "broadcast")
	rec = call("GET", "/resend/broadcasts?limit=1", key, nil)
	expect(rec, http.StatusOK, "list")
	rec = call("GET", "/resend/broadcasts/"+bcID, key, nil)
	expect(rec, http.StatusOK, "broadcast")
	rec = call("PATCH", "/resend/broadcasts/"+bcID, key, map[string]any{"html": "<p>Updated</p>"})
	expect(rec, http.StatusOK, "broadcast")
	rec = call("POST", "/resend/broadcasts/"+bcID+"/send", key, nil)
	expect(rec, http.StatusOK, "")
	rec = call("POST", "/resend/broadcasts", key, map[string]any{
		"segment_id": audID, "from": "news@example.com", "subject": "Delete me", "html": "<p>x</p>",
	})
	delBcID := refID(rec, http.StatusCreated, "broadcast")
	rec = call("DELETE", "/resend/broadcasts/"+delBcID, key, nil)
	expect(rec, http.StatusOK, "broadcast")
	rec = call("DELETE", "/resend/audiences/"+audID, key, nil)
	expect(rec, http.StatusOK, "audience")

	// API keys: list, create, delete.
	rec = call("GET", "/resend/api-keys", key, nil)
	expect(rec, http.StatusOK, "list")
	rec = call("POST", "/resend/api-keys", key, map[string]any{"name": "Conformance key", "permission": "full_access"})
	keyID := refID(rec, http.StatusCreated, "api_key")
	rec = call("DELETE", "/resend/api-keys/"+keyID, key, nil)
	expect(rec, http.StatusOK, "api_key")

	// Webhooks: create, list, get, patch, delete.
	rec = call("POST", "/resend/webhooks", key, map[string]any{
		"endpoint": "http://127.0.0.1:9999/hook", "events": []string{"email.sent"},
	})
	hookID := refID(rec, http.StatusCreated, "webhook")
	rec = call("GET", "/resend/webhooks", key, nil)
	expect(rec, http.StatusOK, "list")
	rec = call("GET", "/resend/webhooks/"+hookID, key, nil)
	expect(rec, http.StatusOK, "webhook")
	rec = call("PATCH", "/resend/webhooks/"+hookID, key, map[string]any{"status": "disabled"})
	expect(rec, http.StatusOK, "webhook")
	rec = call("DELETE", "/resend/webhooks/"+hookID, key, nil)
	expect(rec, http.StatusOK, "webhook")

	// Every registered /resend/* route was exercised above and returned
	// Resend's envelope. Missing one fails this suite.
	for k := range res {
		if !called[k] {
			t.Errorf("conformance suite did not exercise %s", k)
		}
	}
	// Attachment bytes are reachable through the returned download_url path.
	if !strings.Contains(attItem["download_url"].(string), "/v1/inbound/"+inboundID+"/attachments/") {
		t.Fatalf("download_url %v", attItem["download_url"])
	}
}
