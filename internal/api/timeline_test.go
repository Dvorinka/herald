package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestContactTimelineMergesEventsAndEmails(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	proj, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	rec := jsonRequest(t, r, "POST", "/v1/contacts", key, map[string]any{"email_address": "ada@example.com"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create contact: %d %s", rec.Code, rec.Body)
	}
	ada := mustJSON[contactBody](t, rec.Body.Bytes())

	// App event + subscription change (contact-scoped events), then an
	// email to ada (and one to someone else, which must not appear).
	if _, err := d.Store.IngestAppEvent(ctx, proj.ID, "user.signed_up", ada.ID, map[string]any{"plan": "pro"}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	topic, err := d.Store.CreateTopic(ctx, proj.ID, "Newsletter")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.SetSubscription(ctx, proj.ID, ada.ID, topic.ID, "subscribed", store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.Store.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: proj.ID, Sender: "news@example.com", Subject: "Welcome", To: []string{"ada@example.com"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.Store.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: proj.ID, Sender: "news@example.com", Subject: "Not for ada", To: []string{"bea@example.com"},
	}); err != nil {
		t.Fatal(err)
	}

	rec = jsonRequest(t, r, "GET", "/v1/contacts/"+ada.ID+"/timeline?limit=2", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("timeline: %d %s", rec.Code, rec.Body)
	}
	page := mustJSON[struct {
		Data []struct {
			Kind    string `json:"kind"`
			ID      string `json:"id"`
			Type    string `json:"type"`
			Subject string `json:"subject"`
			Status  string `json:"status"`
		} `json:"data"`
		NextCursor *string `json:"next_cursor"`
	}](t, rec.Body.Bytes())
	if len(page.Data) != 2 || page.NextCursor == nil {
		t.Fatalf("first page %+v", page)
	}
	rec = jsonRequest(t, r, "GET", "/v1/contacts/"+ada.ID+"/timeline?limit=2&cursor="+*page.NextCursor, key, nil, nil)
	page2 := mustJSON[struct {
		Data []struct {
			Kind    string `json:"kind"`
			ID      string `json:"id"`
			Type    string `json:"type"`
			Subject string `json:"subject"`
			Status  string `json:"status"`
		} `json:"data"`
	}](t, rec.Body.Bytes())

	kinds := map[string]int{}
	types := map[string]int{}
	var emailSubject string
	for _, item := range append(page.Data, page2.Data...) {
		kinds[item.Kind]++
		types[item.Type]++
		if item.Kind == "email" {
			emailSubject = item.Subject
		}
	}
	// contact.created, user.signed_up, contact.subscribed + 1 email.
	if kinds["event"] != 3 || kinds["email"] != 1 || emailSubject != "Welcome" {
		t.Fatalf("timeline kinds %v email %q pages %+v %+v", kinds, emailSubject, page, page2)
	}
	if types["user.signed_up"] != 1 || types["contact.subscribed"] != 1 || types["contact.created"] != 1 {
		t.Fatalf("timeline types %v", types)
	}

	// Unknown contact 404s; garbage cursor 400s.
	rec = jsonRequest(t, r, "GET", "/v1/contacts/ct_nope/timeline", key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown contact: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/contacts/"+ada.ID+"/timeline?cursor=junk", key, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("junk cursor: %d %s", rec.Code, rec.Body)
	}
}
