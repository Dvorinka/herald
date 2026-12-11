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
	tpl, err := d.Store.CreateTemplate(ctx, proj.ID, "confirm", "Confirm your subscription", nil, &body)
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
	dom, err := d.Store.CreateDomain(ctx, proj.ID, "example.com", nil, nil, []byte("sealed"), &pub)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.MarkDomainChecked(ctx, dom.ID, "verified"); err != nil {
		t.Fatal(err)
	}
	body := "Hi {{name}} — unsubscribe anytime: {{unsubscribe_url}}"
	tpl, err := d.Store.CreateTemplate(ctx, proj.ID, "news", "News", nil, &body)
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
