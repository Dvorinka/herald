package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/optintoken"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// doPreferencesJSON is doSession with a JSON body and an optional CSRF header
// value (pass "" to omit it, "csrf" to echo the cookie, anything else raw).
func doPreferencesJSON(t *testing.T, h http.Handler, method, path, session, csrf, csrfHeader, body string) (*httptest.ResponseRecorder, map[string]any, errorBody) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if session != "" {
		req.AddCookie(&http.Cookie{Name: "herald_session", Value: session})
	}
	if csrf != "" {
		req.AddCookie(&http.Cookie{Name: "herald_csrf", Value: csrf})
	}
	if csrfHeader == "csrf" {
		req.Header.Set("X-Herald-CSRF", csrf)
	} else if csrfHeader != "" {
		req.Header.Set("X-Herald-CSRF", csrfHeader)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	if rec.Code < 400 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s: decode: %v (%s)", method, path, err, rec.Body)
		}
	}
	var eb errorBody
	if rec.Code >= 400 {
		if err := json.Unmarshal(rec.Body.Bytes(), &eb); err != nil || eb.Error.Code == "" {
			t.Fatalf("%s %s: %d with a body that is not herald's error shape: %s", method, path, rec.Code, rec.Body)
		}
	}
	return rec, out, eb
}

func prefsOf(t *testing.T, body map[string]any) (string, string, string) {
	t.Helper()
	theme, _ := body["theme"].(string)
	density, _ := body["density"].(string)
	timezone, _ := body["timezone"].(string)
	return theme, density, timezone
}

func TestUserPreferences(t *testing.T) {
	r := New(deps(testdb.New(t)))

	boot, _, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	if boot.Code != http.StatusCreated {
		t.Fatalf("bootstrap: %d %s", boot.Code, boot.Body)
	}
	cookie := sessionCookie(t, boot)
	csrf := csrfCookie(t, boot)

	// Defaults before anything is set.
	rec, got, _ := doPreferencesJSON(t, r, "GET", "/v1/me/preferences", cookie, csrf, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get defaults: %d %s", rec.Code, rec.Body)
	}
	if theme, density, tz := prefsOf(t, got); theme != "system" || density != "comfortable" || tz != "" {
		t.Fatalf("defaults: got %q %q %q", theme, density, tz)
	}
	if locale, _ := got["locale"].(string); locale != "" {
		t.Fatalf("defaults: locale got %q", locale)
	}

	// PUT is a mutating session call: no CSRF header, then a wrong one.
	if rec, _, eb := doPreferencesJSON(t, r, "PUT", "/v1/me/preferences", cookie, csrf, "", `{"theme":"dark"}`); rec.Code != http.StatusForbidden || eb.Error.Code != "invalid_csrf" {
		t.Fatalf("put without csrf: %d %s", rec.Code, rec.Body)
	}
	if rec, _, eb := doPreferencesJSON(t, r, "PUT", "/v1/me/preferences", cookie, csrf, "not-the-token", `{"theme":"dark"}`); rec.Code != http.StatusForbidden || eb.Error.Code != "invalid_csrf" {
		t.Fatalf("put with wrong csrf: %d %s", rec.Code, rec.Body)
	}

	// Partial update merges: theme and timezone set, density stays default.
	rec, got, _ = doPreferencesJSON(t, r, "PUT", "/v1/me/preferences", cookie, csrf, "csrf", `{"theme":"dark","timezone":"Europe/Prague"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("put theme+timezone: %d %s", rec.Code, rec.Body)
	}
	if theme, density, tz := prefsOf(t, got); theme != "dark" || density != "comfortable" || tz != "Europe/Prague" {
		t.Fatalf("after put: got %q %q %q", theme, density, tz)
	}

	// A second partial update keeps the earlier fields.
	rec, got, _ = doPreferencesJSON(t, r, "PUT", "/v1/me/preferences", cookie, csrf, "csrf", `{"density":"compact"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("put density: %d %s", rec.Code, rec.Body)
	}
	if theme, density, tz := prefsOf(t, got); theme != "dark" || density != "compact" || tz != "Europe/Prague" {
		t.Fatalf("after density put: got %q %q %q", theme, density, tz)
	}

	// GET now returns the stored row.
	rec, got, _ = doPreferencesJSON(t, r, "GET", "/v1/me/preferences", cookie, csrf, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get stored: %d %s", rec.Code, rec.Body)
	}
	if theme, density, tz := prefsOf(t, got); theme != "dark" || density != "compact" || tz != "Europe/Prague" {
		t.Fatalf("stored: got %q %q %q", theme, density, tz)
	}

	// Locale merges like the other fields and accepts en/cs/empty only.
	rec, got, _ = doPreferencesJSON(t, r, "PUT", "/v1/me/preferences", cookie, csrf, "csrf", `{"locale":"cs"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("put locale: %d %s", rec.Code, rec.Body)
	}
	if locale, _ := got["locale"].(string); locale != "cs" {
		t.Fatalf("after locale put: got %q", locale)
	}
	if theme, density, tz := prefsOf(t, got); theme != "dark" || density != "compact" || tz != "Europe/Prague" {
		t.Fatalf("locale put clobbered other fields: got %q %q %q", theme, density, tz)
	}

	// Empty timezone clears back to the browser zone.
	rec, got, _ = doPreferencesJSON(t, r, "PUT", "/v1/me/preferences", cookie, csrf, "csrf", `{"timezone":""}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("put clear timezone: %d %s", rec.Code, rec.Body)
	}
	if _, _, tz := prefsOf(t, got); tz != "" {
		t.Fatalf("timezone not cleared: %q", tz)
	}

	// ui_prefs partial merge, persistence, unknown-key and size rejection.
	rec, got, _ = doPreferencesJSON(t, r, "PUT", "/v1/me/preferences", cookie, csrf, "csrf", `{"ui_prefs":{"default_range":"30d","pinned_nav":["emails"]}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("put ui_prefs: %d %s", rec.Code, rec.Body)
	}
	rec, got, _ = doPreferencesJSON(t, r, "PUT", "/v1/me/preferences", cookie, csrf, "csrf", `{"ui_prefs":{"hidden_nav":["costs"]}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("merge ui_prefs: %d %s", rec.Code, rec.Body)
	}
	ui, _ := got["ui_prefs"].(map[string]any)
	if ui["default_range"] != "30d" || len(ui["pinned_nav"].([]any)) != 1 || len(ui["hidden_nav"].([]any)) != 1 {
		t.Fatalf("unexpected merged ui_prefs: %#v", ui)
	}
	if rec, _, eb := doPreferencesJSON(t, r, "PUT", "/v1/me/preferences", cookie, csrf, "csrf", `{"ui_prefs":{"unknown_key":true}}`); rec.Code != http.StatusBadRequest || eb.Error.Code != "invalid_request" {
		t.Fatalf("unknown ui_prefs key: %d %s", rec.Code, rec.Body)
	}
	big := `{"ui_prefs":{"accent":"` + strings.Repeat("a", 33000) + `"}}`
	if rec, _, eb := doPreferencesJSON(t, r, "PUT", "/v1/me/preferences", cookie, csrf, "csrf", big); rec.Code != http.StatusBadRequest || eb.Error.Code != "invalid_request" {
		t.Fatalf("oversized ui_prefs: %d %s", rec.Code, rec.Body)
	}

	// Closed key set: bad values are 400 invalid_request and change nothing.
	for _, body := range []string{`{"theme":"purple"}`, `{"density":"cozy"}`, `{"timezone":"Mars/Olympus_Mons"}`, `{"locale":"de"}`} {
		if rec, _, eb := doPreferencesJSON(t, r, "PUT", "/v1/me/preferences", cookie, csrf, "csrf", body); rec.Code != http.StatusBadRequest || eb.Error.Code != "invalid_request" {
			t.Fatalf("put %s: %d %s", body, rec.Code, rec.Body)
		}
	}
	rec, got, _ = doPreferencesJSON(t, r, "GET", "/v1/me/preferences", cookie, csrf, "", "")
	if theme, density, tz := prefsOf(t, got); theme != "dark" || density != "compact" || tz != "" {
		t.Fatalf("after rejected puts: got %q %q %q", theme, density, tz)
	}

	// No session at all.
	if rec, _, eb := doPreferencesJSON(t, r, "GET", "/v1/me/preferences", "", "", "", ""); rec.Code != http.StatusUnauthorized || eb.Error.Code != "unauthorized" {
		t.Fatalf("get without session: %d %s", rec.Code, rec.Body)
	}
}

func TestUserPreferencesRejectAPIKey(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	for _, method := range []string{"GET", "PUT"} {
		var body any
		if method == "PUT" {
			body = map[string]any{"theme": "dark"}
		}
		rec := jsonRequest(t, r, method, "/v1/me/preferences", key, body, nil)
		var eb errorBody
		if err := json.Unmarshal(rec.Body.Bytes(), &eb); err != nil || rec.Code != http.StatusUnauthorized || eb.Error.Code != "unauthorized" {
			t.Fatalf("%s with api key: %d %s", method, rec.Code, rec.Body)
		}
	}
}

func testSecretKey() secret.Key {
	var k secret.Key
	for i := range k {
		k[i] = byte(i + 1)
	}
	return k
}

func TestDoubleOptInPreferencesAndOneClick(t *testing.T) {
	ctx := context.Background()
	sk := testSecretKey()
	d0 := deps(testdb.New(t))
	proj, _, key, err := d0.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	d := d0
	d.SecretKey = sk
	d.PublicURL = "https://mail.example.com"
	ensureTestDomain(t, d, proj.ID, "example.com")
	r := New(d)

	topic, err := d.Store.CreateTopic(ctx, proj.ID, "Newsletter")
	if err != nil {
		t.Fatal(err)
	}
	ct, err := d.Store.CreateContact(ctx, proj.ID, "ada@example.com", nil, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	body := "Confirm for {{topic}} ({{email}}): {{confirm_url}}"
	tpl, err := d.Store.CreateTemplate(ctx, proj.ID, "confirm", "Confirm your subscription", nil, &body, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Without a public URL the opt-in cannot build its link.
	bare := New(deps(d.DB))
	rec := jsonRequest(t, bare, "POST", "/v1/contacts/"+ct.ID+"/subscriptions/"+topic.ID+"/optin-request", key,
		map[string]any{"template_id": tpl.ID, "from": "news@example.com"}, nil)
	var eb errorBody
	_ = json.Unmarshal(rec.Body.Bytes(), &eb)
	if rec.Code != http.StatusUnprocessableEntity || eb.Error.Code != "public_url_not_configured" {
		t.Fatalf("no public url: %d %s", rec.Code, rec.Body)
	}

	rec = jsonRequest(t, r, "POST", "/v1/contacts/"+ct.ID+"/subscriptions/"+topic.ID+"/optin-request", key,
		map[string]any{"template_id": tpl.ID, "from": "news@example.com"}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("optin request: %d %s", rec.Code, rec.Body)
	}
	subs, err := d.Store.ListSubscriptions(ctx, proj.ID, ct.ID)
	if err != nil || len(subs) != 1 || subs[0].Status != "pending" {
		t.Fatalf("pending subscription %+v %v", subs, err)
	}

	// The confirmation email carries the link; following it subscribes.
	var text *string
	if err := d.DB.QueryRow(ctx, `SELECT text FROM emails WHERE project_id = $1`, proj.ID).Scan(&text); err != nil || text == nil {
		t.Fatalf("confirmation email: %v", err)
	}
	idx := strings.Index(*text, "https://mail.example.com/optin/confirm/")
	if idx < 0 {
		t.Fatalf("confirm url missing in %q", *text)
	}
	confirmURL := (*text)[idx:]
	confirmURL = strings.Fields(confirmURL)[0]
	req := httptest.NewRequest("GET", confirmURL, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "subscribed") {
		t.Fatalf("confirm page: %d %s", w.Code, w.Body)
	}
	subs, _ = d.Store.ListSubscriptions(ctx, proj.ID, ct.ID)
	if len(subs) != 1 || subs[0].Status != "subscribed" {
		t.Fatalf("after confirm %+v", subs)
	}

	// Already subscribed: a second request conflicts.
	rec = jsonRequest(t, r, "POST", "/v1/contacts/"+ct.ID+"/subscriptions/"+topic.ID+"/optin-request", key,
		map[string]any{"template_id": tpl.ID, "from": "news@example.com"}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("second optin: %d %s", rec.Code, rec.Body)
	}

	// Preference center: unchecking the topic unsubscribes.
	tok := optintoken.Mint(sk[:], time.Hour, optintoken.Claims{
		Purpose: optintoken.PurposeContact, ProjectID: proj.ID, ContactID: ct.ID,
	})
	req = httptest.NewRequest("GET", "/preferences/"+tok, nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Newsletter") {
		t.Fatalf("preferences page: %d %s", w.Code, w.Body)
	}
	form := url.Values{}
	req = httptest.NewRequest("POST", "/preferences/"+tok, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("save preferences: %d %s", w.Code, w.Body)
	}
	subs, _ = d.Store.ListSubscriptions(ctx, proj.ID, ct.ID)
	if len(subs) != 1 || subs[0].Status != "unsubscribed" {
		t.Fatalf("after prefs %+v", subs)
	}

	// Resubscribe via prefs (checked), then one-click unsubscribe with a
	// topic-scoped token.
	form.Set("topic_"+topic.ID, "subscribed")
	req = httptest.NewRequest("POST", "/preferences/"+tok, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	tokTopic := optintoken.Mint(sk[:], time.Hour, optintoken.Claims{
		Purpose: optintoken.PurposeContact, ProjectID: proj.ID, ContactID: ct.ID, TopicID: topic.ID,
	})
	req = httptest.NewRequest("POST", "/unsubscribe/"+tokTopic, nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("one-click: %d %s", w.Code, w.Body)
	}
	subs, _ = d.Store.ListSubscriptions(ctx, proj.ID, ct.ID)
	if len(subs) != 1 || subs[0].Status != "unsubscribed" {
		t.Fatalf("after one-click %+v", subs)
	}
	// A confirm-purpose token must not work as a contact token.
	badTok := optintoken.Mint(sk[:], time.Hour, optintoken.Claims{
		Purpose: optintoken.PurposeConfirm, ProjectID: proj.ID, ContactID: ct.ID, TopicID: topic.ID,
	})
	req = httptest.NewRequest("GET", "/preferences/"+badTok, nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("confirm token at preferences: %d", w.Code)
	}
}

func TestBroadcastOneClickHeaders(t *testing.T) {
	ctx := context.Background()
	sk := testSecretKey()
	d := deps(testdb.New(t))
	d.SecretKey = sk
	d.PublicURL = "https://mail.example.com"
	proj, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	pub := "public-key"
	dom, err := d.Store.CreateDomain(ctx, proj.ID, "example.com", nil, nil, nil, []byte("sealed"), &pub)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.MarkDomainChecked(ctx, dom.ID, "verified"); err != nil {
		t.Fatal(err)
	}
	body := "Hi {{name}} — unsubscribe anytime: {{unsubscribe_url}}"
	tpl, err := d.Store.CreateTemplate(ctx, proj.ID, "news", "News", nil, &body, nil)
	if err != nil {
		t.Fatal(err)
	}
	topic, err := d.Store.CreateTopic(ctx, proj.ID, "Newsletter")
	if err != nil {
		t.Fatal(err)
	}
	ct, err := d.Store.CreateContact(ctx, proj.ID, "ada@example.com", []byte(`{"name":"Ada"}`), store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.SetSubscription(ctx, proj.ID, ct.ID, topic.ID, "subscribed", store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	rec := jsonRequest(t, r, "POST", "/v1/broadcasts", key, map[string]any{
		"name": "Launch", "template_id": tpl.ID, "from": "news@example.com", "topic_id": topic.ID,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create broadcast: %d %s", rec.Code, rec.Body)
	}
	bc := mustJSON[struct {
		ID string `json:"id"`
	}](t, rec.Body.Bytes())
	rec = jsonRequest(t, r, "POST", "/v1/broadcasts/"+bc.ID+"/start", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	if _, err := d.Store.FanOutBroadcastOnce(ctx, store.FanOutOptions{PublicURL: "https://mail.example.com", TokenKey: sk[:]}); err != nil {
		t.Fatal(err)
	}
	var text, headers string
	if err := d.DB.QueryRow(ctx, `SELECT text, headers::text FROM emails WHERE project_id = $1`, proj.ID).Scan(&text, &headers); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "https://mail.example.com/unsubscribe/") {
		t.Fatalf("unsubscribe_url not rendered: %q", text)
	}
	if !strings.Contains(headers, "List-Unsubscribe") || !strings.Contains(headers, "List-Unsubscribe=One-Click") {
		t.Fatalf("headers %s", headers)
	}
	// The minted token actually unsubscribes this contact from the topic.
	token := text[strings.Index(text, "https://mail.example.com/unsubscribe/")+len("https://mail.example.com/unsubscribe/"):]
	token = strings.Fields(token)[0]
	req := httptest.NewRequest("POST", "/unsubscribe/"+token, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("one-click from broadcast: %d %s", w.Code, w.Body)
	}
	subs, _ := d.Store.ListSubscriptions(ctx, proj.ID, ct.ID)
	if len(subs) != 1 || subs[0].Status != "unsubscribed" {
		t.Fatalf("after broadcast one-click %+v", subs)
	}
}

func TestProjectBrandingPreferenceCenter(t *testing.T) {
	ctx := context.Background()
	sk := testSecretKey()
	d := deps(testdb.New(t))
	d.SecretKey = sk
	proj, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	ct, err := d.Store.CreateContact(ctx, proj.ID, "ada@example.com", nil, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	// No topics on purpose: the generic sender wording is on this page.
	tok := optintoken.Mint(sk[:], time.Hour, optintoken.Claims{
		Purpose: optintoken.PurposeContact, ProjectID: proj.ID, ContactID: ct.ID,
	})
	page := func() string {
		t.Helper()
		req := httptest.NewRequest("GET", "/preferences/"+tok, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("preferences page: %d %s", w.Code, w.Body)
		}
		return w.Body.String()
	}
	type branding struct {
		BrandColor *string `json:"brand_color"`
		BrandName  *string `json:"brand_name"`
	}
	getBranding := func() branding {
		t.Helper()
		rec := jsonRequest(t, r, "GET", "/v1/projects/acme", key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("get project: %d %s", rec.Code, rec.Body)
		}
		return mustJSON[branding](t, rec.Body.Bytes())
	}

	// Default rendering is unbranded.
	if got := getBranding(); got.BrandColor != nil || got.BrandName != nil {
		t.Fatalf("new project branding = %+v, want nulls", got)
	}
	if html := page(); !strings.Contains(html, "This sender has no topics.") || strings.Contains(html, "#1a2B3c") {
		t.Fatalf("default page not unbranded: %s", html)
	}

	// Only a strict #rrggbb color is accepted; anything else is 400 and
	// changes nothing (a raw CSS value must never reach the stylesheet).
	for _, color := range []string{"red", "1a2B3c", "#12345", "#1234567", "#12g456", "red;}</style><script>"} {
		rec := jsonRequest(t, r, "PATCH", "/v1/projects/acme", key, map[string]any{"brand_color": color}, nil)
		if rec.Code != http.StatusBadRequest || apiKeyErrorCode(t, rec) != "invalid_request" {
			t.Fatalf("patch brand_color %q: %d %s", color, rec.Code, rec.Body)
		}
	}
	if got := getBranding(); got.BrandColor != nil {
		t.Fatalf("rejected colors stored: %+v", got)
	}

	// A branding-only patch (admin scope) sets both fields and persists.
	rec := jsonRequest(t, r, "PATCH", "/v1/projects/acme", key, map[string]any{
		"brand_color": "#1a2B3c", "brand_name": "Acme News",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch branding: %d %s", rec.Code, rec.Body)
	}
	if got := mustJSON[branding](t, rec.Body.Bytes()); got.BrandColor == nil || *got.BrandColor != "#1a2B3c" || got.BrandName == nil || *got.BrandName != "Acme News" {
		t.Fatalf("patch response branding = %+v", got)
	}
	if got := getBranding(); got.BrandColor == nil || *got.BrandColor != "#1a2B3c" || got.BrandName == nil || *got.BrandName != "Acme News" {
		t.Fatalf("stored branding = %+v", got)
	}

	// The hosted page now carries the accent and the brand name, and drops
	// the generic sender wording.
	html := page()
	if !strings.Contains(html, "background:#1a2B3c") || !strings.Contains(html, "h1{color:#1a2B3c}") || !strings.Contains(html, "a{color:#1a2B3c}") {
		t.Fatalf("branded page missing accent style: %s", html)
	}
	if !strings.Contains(html, "Acme News has no topics.") || strings.Contains(html, "This sender") {
		t.Fatalf("branded page missing brand name: %s", html)
	}

	// The brand name is user input: it is escaped, never raw HTML.
	rec = jsonRequest(t, r, "PATCH", "/v1/projects/acme", key, map[string]any{
		"brand_name": "<script>alert(1)</script>",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch script brand_name: %d %s", rec.Code, rec.Body)
	}
	if html := page(); strings.Contains(html, "<script>alert(1)</script>") || !strings.Contains(html, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("brand name not escaped: %s", html)
	}

	// Explicit null clears branding back to the default rendering.
	rec = jsonRequest(t, r, "PATCH", "/v1/projects/acme", key, map[string]any{
		"brand_color": nil, "brand_name": nil,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear branding: %d %s", rec.Code, rec.Body)
	}
	if got := getBranding(); got.BrandColor != nil || got.BrandName != nil {
		t.Fatalf("after clear branding = %+v, want nulls", got)
	}
	if html := page(); !strings.Contains(html, "This sender has no topics.") || strings.Contains(html, "#1a2B3c") {
		t.Fatalf("cleared page not back to default: %s", html)
	}
}

func TestOptInConfirmTokenIsSingleUseAndRejectsAfterUnsubscribe(t *testing.T) {
	ctx := context.Background()
	sk := testSecretKey()
	d := deps(testdb.New(t))
	d.SecretKey = sk
	d.PublicURL = "https://mail.example.com"
	proj, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	ensureTestDomain(t, d, proj.ID, "example.com")
	topic, err := d.Store.CreateTopic(ctx, proj.ID, "Newsletter")
	if err != nil {
		t.Fatal(err)
	}
	ct, err := d.Store.CreateContact(ctx, proj.ID, "ada@example.com", nil, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	body := "Confirm for {{topic}}: {{confirm_url}}"
	tpl, err := d.Store.CreateTemplate(ctx, proj.ID, "confirm", "Confirm", nil, &body, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/contacts/"+ct.ID+"/subscriptions/"+topic.ID+"/optin-request", key,
		map[string]any{"template_id": tpl.ID, "from": "news@example.com"}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("optin request: %d %s", rec.Code, rec.Body)
	}
	var text *string
	if err := d.DB.QueryRow(ctx, `SELECT text FROM emails WHERE project_id = $1`, proj.ID).Scan(&text); err != nil || text == nil {
		t.Fatalf("confirmation email: %v", err)
	}
	idx := strings.Index(*text, "https://mail.example.com/optin/confirm/")
	if idx < 0 {
		t.Fatalf("confirm url missing in %q", *text)
	}
	confirmURL := strings.Fields((*text)[idx:])[0]

	confirm := func(want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("GET", confirmURL, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("confirm GET: %d %s, want %d", w.Code, w.Body, want)
		}
		return w
	}
	statusOf := func() string {
		t.Helper()
		subs, err := d.Store.ListSubscriptions(ctx, proj.ID, ct.ID)
		if err != nil || len(subs) != 1 {
			t.Fatalf("subscriptions %+v (%v)", subs, err)
		}
		return subs[0].Status
	}
	confirm(http.StatusOK)
	if got := statusOf(); got != "subscribed" {
		t.Fatalf("after confirm status = %q, want subscribed", got)
	}
	// Replaying the same token after it was consumed must fail.
	if w := confirm(http.StatusBadRequest); !strings.Contains(w.Body.String(), "no longer valid") {
		t.Fatalf("replay page %q", w.Body.String())
	}
	if got := statusOf(); got != "subscribed" {
		t.Fatalf("after replay status = %q, want subscribed", got)
	}

	// Unsubscribe through the one-click endpoint, then replay the old confirm
	// token: it must not flip the subscription back.
	unsubTok := optintoken.Mint(sk[:], time.Hour, optintoken.Claims{
		Purpose: optintoken.PurposeContact, ProjectID: proj.ID, ContactID: ct.ID, TopicID: topic.ID,
	})
	req := httptest.NewRequest("POST", "/unsubscribe/"+unsubTok, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("one-click unsubscribe: %d %s", w.Code, w.Body)
	}
	if got := statusOf(); got != "unsubscribed" {
		t.Fatalf("after unsubscribe status = %q, want unsubscribed", got)
	}
	confirm(http.StatusBadRequest)
	if got := statusOf(); got != "unsubscribed" {
		t.Fatalf("replay after unsubscribe changed status to %q, want unsubscribed", got)
	}
	var subscribedEvents int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM events WHERE project_id = $1 AND type = 'contact.subscribed' AND subject_id = $2`, proj.ID, ct.ID).Scan(&subscribedEvents); err != nil {
		t.Fatal(err)
	}
	if subscribedEvents != 1 {
		t.Fatalf("contact.subscribed events = %d, want 1", subscribedEvents)
	}

	// A fresh opt-in request can still confirm with its own token after the
	// prior unsubscribe (new pending state).
	rec = jsonRequest(t, r, "POST", "/v1/contacts/"+ct.ID+"/subscriptions/"+topic.ID+"/optin-request", key,
		map[string]any{"template_id": tpl.ID, "from": "news@example.com"}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("second optin request: %d %s", rec.Code, rec.Body)
	}
	if err := d.DB.QueryRow(ctx, `SELECT text FROM emails WHERE project_id = $1 ORDER BY created_at DESC LIMIT 1`, proj.ID).Scan(&text); err != nil || text == nil {
		t.Fatalf("second confirmation email: %v", err)
	}
	idx = strings.Index(*text, "https://mail.example.com/optin/confirm/")
	if idx < 0 {
		t.Fatalf("second confirm url missing in %q", *text)
	}
	confirmURL = strings.Fields((*text)[idx:])[0]
	confirm(http.StatusOK)
	if got := statusOf(); got != "subscribed" {
		t.Fatalf("after second confirm status = %q, want subscribed", got)
	}
}
