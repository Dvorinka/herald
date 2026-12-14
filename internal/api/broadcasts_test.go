package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestBroadcastLifecycle(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	proj, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	// Verified sending domain + template + segment + one suppressed contact.
	pub := "public-key"
	dom, err := d.Store.CreateDomain(ctx, proj.ID, "example.com", nil, nil, nil, []byte("sealed"), &pub)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.MarkDomainChecked(ctx, dom.ID, "verified"); err != nil {
		t.Fatal(err)
	}
	tpl, err := d.Store.CreateTemplate(ctx, proj.ID, "hello", "Hi {{name}}", nil, strPtr("Hello {{name}}, plan {{plan}}"), nil)
	if err != nil {
		t.Fatal(err)
	}
	seg, err := d.Store.CreateSegment(ctx, proj.ID, "all", store.SegmentDefinition{})
	if err != nil {
		t.Fatal(err)
	}
	mkContact := func(email string, props map[string]any) string {
		t.Helper()
		raw, _ := json.Marshal(props)
		ct, err := d.Store.CreateContact(ctx, proj.ID, email, raw, store.EventActor{})
		if err != nil {
			t.Fatal(err)
		}
		return ct.ID
	}
	mkContact("ada@example.com", map[string]any{"name": "Ada", "plan": "pro"})
	mkContact("bea@example.com", map[string]any{"name": "Bea", "plan": "free"})
	mkContact("cy@example.com", map[string]any{"name": "Cy"}) // no plan: render fails
	badAddr := "bea@example.com"
	if _, err := d.Store.CreateSuppression(ctx, proj.ID, "manual", &badAddr, nil, "unsubscribed by hand", nil); err != nil {
		t.Fatal(err)
	}

	create := func(body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		return jsonRequest(t, r, "POST", "/v1/broadcasts", key, body, nil)
	}
	// Audience required, template must exist, from-domain must be verified.
	if rec := create(map[string]any{"name": "x", "template_id": tpl.ID, "from": "news@example.com"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("no audience: %d %s", rec.Code, rec.Body)
	}
	if rec := create(map[string]any{"name": "x", "template_id": "tp_nope", "from": "news@example.com", "segment_id": seg.ID}); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad template: %d %s", rec.Code, rec.Body)
	}
	if rec := create(map[string]any{"name": "x", "template_id": tpl.ID, "from": "news@other.example.net", "segment_id": seg.ID}); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unverified domain: %d %s", rec.Code, rec.Body)
	}

	rec := create(map[string]any{"name": "Launch", "template_id": tpl.ID, "from": "News <news@example.com>", "segment_id": seg.ID})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create broadcast: %d %s", rec.Code, rec.Body)
	}
	bc := mustJSON[struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		From   string `json:"from"`
	}](t, rec.Body.Bytes())
	if bc.Status != "draft" || bc.From != "news@example.com" {
		t.Fatalf("broadcast %+v", bc)
	}

	// Pause on a draft conflicts; start begins fan-out.
	rec = jsonRequest(t, r, "POST", "/v1/broadcasts/"+bc.ID+"/pause", key, nil, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("pause draft: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/broadcasts/"+bc.ID+"/start", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}

	for i := 0; i < 5; i++ {
		progress, err := d.Store.FanOutBroadcastOnce(ctx, store.FanOutOptions{})
		if err != nil {
			t.Fatalf("fan-out: %v", err)
		}
		if !progress {
			break
		}
	}
	rec = jsonRequest(t, r, "GET", "/v1/broadcasts/"+bc.ID, key, nil, nil)
	got := mustJSON[struct {
		Status          string `json:"status"`
		RecipientCount  int    `json:"recipient_count"`
		SuppressedCount int    `json:"suppressed_count"`
		FailedCount     int    `json:"failed_count"`
		PendingCount    int    `json:"pending_count"`
	}](t, rec.Body.Bytes())
	if got.Status != "completed" || got.RecipientCount != 3 || got.SuppressedCount != 1 || got.FailedCount != 1 || got.PendingCount != 1 {
		t.Fatalf("completed broadcast %+v", got)
	}

	// The queued email is rendered per contact and carries the broadcast header.
	var subject, headers string
	if err := d.DB.QueryRow(ctx, `SELECT subject, headers::text FROM emails WHERE project_id = $1 AND status = 'queued'`, proj.ID).Scan(&subject, &headers); err != nil {
		t.Fatalf("queued email: %v", err)
	}
	if subject != "Hi Ada" {
		t.Fatalf("subject %q", subject)
	}
	var hc map[string]string
	if err := json.Unmarshal([]byte(headers), &hc); err != nil || hc["X-Herald-Broadcast-ID"] != bc.ID {
		t.Fatalf("headers %s", headers)
	}

	// Started/completed events landed once each.
	events, _, err := d.Store.ListEvents(ctx, proj.ID, bc.ID, "", "", 50)
	if err != nil {
		t.Fatal(err)
	}
	types := map[string]int{}
	for _, e := range events {
		types[e.Type]++
	}
	if types["broadcast.started"] != 1 || types["broadcast.completed"] != 1 {
		t.Fatalf("broadcast events %v", types)
	}

	// Cancel after completion conflicts; a scheduled broadcast stays put
	// until started manually (fan-out must not claim it early).
	rec = jsonRequest(t, r, "POST", "/v1/broadcasts/"+bc.ID+"/cancel", key, nil, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("cancel completed: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/broadcasts", key, map[string]any{
		"name": "Later", "template_id": tpl.ID, "from": "news@example.com",
		"segment_id": seg.ID, "scheduled_at": time.Now().Add(time.Hour).Format(time.RFC3339),
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("scheduled create: %d %s", rec.Code, rec.Body)
	}
	later := mustJSON[struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}](t, rec.Body.Bytes())
	if later.Status != "scheduled" {
		t.Fatalf("later %+v", later)
	}
	progress, err := d.Store.FanOutBroadcastOnce(ctx, store.FanOutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if progress {
		t.Fatalf("fan-out claimed a future-scheduled broadcast")
	}
	rec = jsonRequest(t, r, "POST", "/v1/broadcasts/"+later.ID+"/cancel", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel scheduled: %d %s", rec.Code, rec.Body)
	}
}

func strPtr(s string) *string { return &s }

func TestBroadcastSpikeWarning(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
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
	tpl, err := d.Store.CreateTemplate(ctx, proj.ID, "news", "News", nil, strPtr("Hi {{name}}"), nil)
	if err != nil {
		t.Fatal(err)
	}
	seg, err := d.Store.CreateSegment(ctx, proj.ID, "all", store.SegmentDefinition{})
	if err != nil {
		t.Fatal(err)
	}
	mk := func(email, name string) {
		t.Helper()
		if _, err := d.Store.CreateContact(ctx, proj.ID, email, []byte(`{"name":"`+name+`"}`), store.EventActor{}); err != nil {
			t.Fatal(err)
		}
	}
	mk("ada@example.com", "Ada")
	create := func(name string) map[string]any {
		t.Helper()
		rec := jsonRequest(t, r, "POST", "/v1/broadcasts", key, map[string]any{
			"name": name, "template_id": tpl.ID, "from": "news@example.com", "segment_id": seg.ID,
		}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", name, rec.Code, rec.Body)
		}
		return mustJSON[map[string]any](t, rec.Body.Bytes())
	}
	first := create("first")
	if first["warning"] != nil {
		t.Fatalf("first broadcast warning %v, want null", first["warning"])
	}
	rec := jsonRequest(t, r, "POST", "/v1/broadcasts/"+first["id"].(string)+"/start", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("start first: %d %s", rec.Code, rec.Body)
	}
	for i := 0; i < 3; i++ {
		if _, err := d.Store.FanOutBroadcastOnce(ctx, store.FanOutOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	// Audience quadruples: the next create must warn.
	mk("bea@example.com", "Bea")
	mk("cy@example.com", "Cy")
	mk("dee@example.com", "Dee")
	second := create("second")
	warning, _ := second["warning"].(string)
	if warning == "" {
		t.Fatalf("second broadcast warning missing: %v", second)
	}
}

func TestBroadcastEngagementStats(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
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
	tpl, err := d.Store.CreateTemplate(ctx, proj.ID, "news", "News", nil, strPtr("Hi {{name}}"), nil)
	if err != nil {
		t.Fatal(err)
	}
	topic, err := d.Store.CreateTopic(ctx, proj.ID, "Newsletter")
	if err != nil {
		t.Fatal(err)
	}
	ada, err := d.Store.CreateContact(ctx, proj.ID, "ada@example.com", []byte(`{"name":"Ada"}`), store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	bea, err := d.Store.CreateContact(ctx, proj.ID, "bea@example.com", []byte(`{"name":"Bea"}`), store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	for _, ct := range []store.Contact{ada, bea} {
		if _, err := d.Store.SetSubscription(ctx, proj.ID, ct.ID, topic.ID, "subscribed", store.EventActor{}); err != nil {
			t.Fatal(err)
		}
	}
	rec := jsonRequest(t, r, "POST", "/v1/broadcasts", key, map[string]any{
		"name": "Launch", "template_id": tpl.ID, "from": "news@example.com", "topic_id": topic.ID,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create broadcast: %d %s", rec.Code, rec.Body)
	}
	bcID := mustJSON[struct {
		ID string `json:"id"`
	}](t, rec.Body.Bytes()).ID
	rec = jsonRequest(t, r, "POST", "/v1/broadcasts/"+bcID+"/start", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	for i := 0; i < 3; i++ {
		progress, err := d.Store.FanOutBroadcastOnce(ctx, store.FanOutOptions{})
		if err != nil || !progress {
			break
		}
	}
	emailFor := func(contactID string) string {
		t.Helper()
		var emailID string
		if err := d.DB.QueryRow(ctx, `SELECT email_id FROM broadcast_sends WHERE broadcast_id = $1 AND contact_id = $2`, bcID, contactID).Scan(&emailID); err != nil {
			t.Fatalf("send for %s: %v", contactID, err)
		}
		return emailID
	}
	// Human open + bot open on ada's email; human click on bea's.
	if _, err := d.Store.RecordEvent(ctx, proj.ID, "email.opened", "email", emailFor(ada.ID), map[string]any{"bot": false}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.RecordEvent(ctx, proj.ID, "email.opened", "email", emailFor(ada.ID), map[string]any{"bot": true}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.RecordEvent(ctx, proj.ID, "email.clicked", "email", emailFor(bea.ID), map[string]any{"bot": false, "url": "https://example.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.SetSubscription(ctx, proj.ID, ada.ID, topic.ID, "unsubscribed", store.EventActor{}); err != nil {
		t.Fatal(err)
	}

	rec = jsonRequest(t, r, "GET", "/v1/broadcasts/"+bcID, key, nil, nil)
	got := mustJSON[struct {
		UnsubscribedCount int `json:"unsubscribed_count"`
		OpenedCount       int `json:"opened_count"`
		ClickedCount      int `json:"clicked_count"`
	}](t, rec.Body.Bytes())
	if got.UnsubscribedCount != 1 || got.OpenedCount != 1 || got.ClickedCount != 1 {
		t.Fatalf("engagement stats %+v", got)
	}
}
