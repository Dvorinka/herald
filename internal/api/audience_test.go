package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func mustJSON[T any](t *testing.T, body []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("response json %v: %s", err, body)
	}
	return v
}

func TestTopicsSubscriptionsAndSegments(t *testing.T) {
	d := deps(testdb.New(t))
	proj, _, key, err := d.Store.CreateProject(context.Background(), "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	// Topics: create, duplicate, rename onto a taken name.
	rec := jsonRequest(t, r, "POST", "/v1/topics", key, map[string]any{"name": "Newsletter"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create topic: %d %s", rec.Code, rec.Body)
	}
	news := mustJSON[struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}](t, rec.Body.Bytes())
	rec = jsonRequest(t, r, "POST", "/v1/topics", key, map[string]any{"name": "Newsletter"}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate topic: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/topics", key, map[string]any{"name": "Product updates"}, nil)
	updates := mustJSON[struct {
		ID string `json:"id"`
	}](t, rec.Body.Bytes())
	rec = jsonRequest(t, r, "PATCH", "/v1/topics/"+updates.ID, key, map[string]any{"name": "Newsletter"}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("rename onto taken topic: %d %s", rec.Code, rec.Body)
	}

	// Contacts to segment over.
	for _, in := range []map[string]any{
		{"email_address": "ada@example.com", "properties": map[string]any{"plan": "pro"}},
		{"email_address": "bea@shop.example.org", "properties": map[string]any{"plan": "free", "beta": true}},
		{"email_address": "cy@example.com", "properties": map[string]any{}},
	} {
		rec = jsonRequest(t, r, "POST", "/v1/contacts", key, in, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create contact %v: %d %s", in["email_address"], rec.Code, rec.Body)
		}
	}
	rec = jsonRequest(t, r, "GET", "/v1/contacts?limit=200", key, nil, nil)
	list := mustJSON[struct {
		Data []contactBody `json:"data"`
	}](t, rec.Body.Bytes())
	byEmail := map[string]string{}
	for _, ct := range list.Data {
		byEmail[ct.EmailAddress] = ct.ID
	}

	// Subscriptions: set subscribed, repeat is a no-op, then unsubscribe.
	ada := byEmail["ada@example.com"]
	rec = jsonRequest(t, r, "PUT", "/v1/contacts/"+ada+"/subscriptions/"+news.ID, key,
		map[string]any{"status": "subscribed"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("subscribe: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PUT", "/v1/contacts/"+ada+"/subscriptions/"+news.ID, key,
		map[string]any{"status": "unsubscribed"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("unsubscribe: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PUT", "/v1/contacts/"+ada+"/subscriptions/"+updates.ID, key,
		map[string]any{"status": "subscribed"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("subscribe updates: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PUT", "/v1/contacts/"+ada+"/subscriptions/"+news.ID, key,
		map[string]any{"status": "bogus"}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad status: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PUT", "/v1/contacts/"+ada+"/subscriptions/top_nope", key,
		map[string]any{"status": "subscribed"}, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown topic: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/contacts/"+ada+"/subscriptions", key, nil, nil)
	subs := mustJSON[struct {
		Data []struct {
			TopicID string `json:"topic_id"`
			Status  string `json:"status"`
		} `json:"data"`
	}](t, rec.Body.Bytes())
	if len(subs.Data) != 2 {
		t.Fatalf("subscriptions %+v", subs)
	}

	// Exactly one subscribed and one unsubscribed event for ada so far
	// (the repeated subscribed set for updates is a different topic).
	events, _, err := d.Store.ListEvents(context.Background(), proj.ID, ada, "", "", 50)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, e := range events {
		counts[e.Type]++
	}
	if counts["contact.subscribed"] != 2 || counts["contact.unsubscribed"] != 1 {
		t.Fatalf("subscription events %v", counts)
	}

	// Segment previews: property equals, exists-false, email substring, topic state.
	preview := func(def map[string]any) int {
		t.Helper()
		rec := jsonRequest(t, r, "POST", "/v1/segments/preview", key, map[string]any{"definition": def}, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("preview %v: %d %s", def, rec.Code, rec.Body)
		}
		return mustJSON[struct {
			Count int `json:"count"`
		}](t, rec.Body.Bytes()).Count
	}
	if n := preview(map[string]any{"properties": map[string]any{"plan": map[string]any{"equals": "pro"}}}); n != 1 {
		t.Fatalf("plan=pro count %d, want 1", n)
	}
	if n := preview(map[string]any{"properties": map[string]any{"plan": map[string]any{"exists": false}}}); n != 1 {
		t.Fatalf("no plan count %d, want 1", n)
	}
	if n := preview(map[string]any{"email_contains": "EXAMPLE.COM"}); n != 2 {
		t.Fatalf("email_contains count %d, want 2", n)
	}
	if n := preview(map[string]any{"topic": map[string]any{"topic_id": news.ID, "status": "unsubscribed"}}); n != 1 {
		t.Fatalf("newsletter unsubscribed count %d, want 1", n)
	}
	if n := preview(map[string]any{"topic": map[string]any{"topic_id": news.ID, "status": "subscribed"}}); n != 0 {
		t.Fatalf("newsletter subscribed count %d, want 0", n)
	}

	// Invalid definitions are rejected.
	for name, def := range map[string]map[string]any{
		"unknown key":    {"nope": true},
		"both ops":       {"properties": map[string]any{"plan": map[string]any{"equals": "pro", "exists": true}}},
		"neither op":     {"properties": map[string]any{"plan": map[string]any{}}},
		"bad operator":   {"properties": map[string]any{"plan": map[string]any{"contains": "pr"}}},
		"bad topic stat": {"topic": map[string]any{"topic_id": news.ID, "status": "maybe"}},
	} {
		rec = jsonRequest(t, r, "POST", "/v1/segments/preview", key, map[string]any{"definition": def}, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("preview %s: %d %s", name, rec.Code, rec.Body)
		}
	}

	// Saved segment carries its live count and pages its contacts.
	rec = jsonRequest(t, r, "POST", "/v1/segments", key, map[string]any{
		"name":       "Example.com pros",
		"definition": map[string]any{"email_contains": "example.com", "properties": map[string]any{"plan": map[string]any{"equals": "pro"}}},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create segment: %d %s", rec.Code, rec.Body)
	}
	seg := mustJSON[struct {
		ID           string `json:"id"`
		ContactCount int    `json:"contact_count"`
	}](t, rec.Body.Bytes())
	if seg.ContactCount != 1 {
		t.Fatalf("segment count %+v", seg)
	}
	rec = jsonRequest(t, r, "GET", "/v1/segments/"+seg.ID+"/contacts", key, nil, nil)
	page := mustJSON[struct {
		Data []contactBody `json:"data"`
	}](t, rec.Body.Bytes())
	if len(page.Data) != 1 || page.Data[0].ID != ada {
		t.Fatalf("segment contacts %+v", page)
	}
	rec = jsonRequest(t, r, "POST", "/v1/segments", key, map[string]any{
		"name": "Example.com pros", "definition": map[string]any{},
	}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate segment: %d %s", rec.Code, rec.Body)
	}

	// Deleting the topic removes subscription rows but keeps contacts.
	rec = jsonRequest(t, r, "DELETE", "/v1/topics/"+news.ID, key, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete topic: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/contacts/"+ada+"/subscriptions", key, nil, nil)
	subs = mustJSON[struct {
		Data []struct {
			TopicID string `json:"topic_id"`
			Status  string `json:"status"`
		} `json:"data"`
	}](t, rec.Body.Bytes())
	if len(subs.Data) != 1 || subs.Data[0].TopicID != updates.ID {
		t.Fatalf("subscriptions after topic delete %+v", subs)
	}
	if n := preview(map[string]any{"topic": map[string]any{"topic_id": updates.ID, "status": "subscribed"}}); n != 1 {
		t.Fatalf("updates subscribed count %d, want 1", n)
	}
}
