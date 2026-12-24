package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func resendRefID(t *testing.T, body []byte, wantObject string) string {
	t.Helper()
	var ref struct {
		Object string `json:"object"`
		ID     string `json:"id"`
	}
	if err := json.Unmarshal(body, &ref); err != nil || ref.Object != wantObject || ref.ID == "" {
		t.Fatalf("ref %q (%v), want object %q with id", body, err, wantObject)
	}
	return ref.ID
}

func TestResendAudiencesAndContactsCRUD(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	// Audience = topic.
	rec := jsonRequest(t, r, "POST", "/resend/audiences", key, map[string]any{"name": "Newsletter"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create audience: %d %s", rec.Code, rec.Body)
	}
	aud := resendRefID(t, rec.Body.Bytes(), "audience")
	var audience struct {
		Object string `json:"object"`
		ID     string `json:"id"`
		Name   string `json:"name"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &audience); err != nil || audience.Name != "Newsletter" {
		t.Fatalf("audience response %q (%v)", rec.Body, err)
	}
	rec = jsonRequest(t, r, "POST", "/resend/audiences", key, map[string]any{"name": "Newsletter"}, nil)
	if rec.Code != http.StatusConflict || resendErr(t, rec.Body.Bytes()).Name != "topic_exists" {
		t.Fatalf("duplicate audience: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/audiences/"+aud, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get audience: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/resend/audiences/"+aud, key, map[string]any{"name": "Product news"}, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), "Product news") {
		t.Fatalf("rename audience: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/resend/audiences", key, map[string]any{"name": "Second"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("second audience: %d %s", rec.Code, rec.Body)
	}
	secondAud := resendRefID(t, rec.Body.Bytes(), "audience")
	rec = jsonRequest(t, r, "GET", "/resend/audiences?limit=1", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list audiences: %d %s", rec.Code, rec.Body)
	}
	var alist struct {
		Object  string `json:"object"`
		HasMore bool   `json:"has_more"`
		Data    []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &alist); err != nil || alist.Object != "list" || len(alist.Data) != 1 || !alist.HasMore || alist.Data[0].ID != secondAud {
		t.Fatalf("audience list %+v (%q)", alist, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/audiences?limit=1&after="+secondAud, key, nil, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), aud) || contains(rec.Body.String(), `"has_more":true`) {
		t.Fatalf("audience page 2: %d %s", rec.Code, rec.Body)
	}

	// Audience contacts = topic subscriptions; first_name/last_name/properties
	// live in the contact's properties JSON.
	rec = jsonRequest(t, r, "POST", "/resend/audiences/"+aud+"/contacts", key, map[string]any{
		"email": "steve@example.com", "first_name": "Steve", "last_name": "Wozniak",
		"properties": map[string]any{"company": "Acme"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add audience contact: %d %s", rec.Code, rec.Body)
	}
	steveID := resendRefID(t, rec.Body.Bytes(), "contact")
	rec = jsonRequest(t, r, "GET", "/resend/audiences/"+aud+"/contacts/"+steveID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get audience contact: %d %s", rec.Code, rec.Body)
	}
	var contact struct {
		Object       string  `json:"object"`
		ID           string  `json:"id"`
		Email        string  `json:"email"`
		FirstName    *string `json:"first_name"`
		LastName     *string `json:"last_name"`
		Unsubscribed bool    `json:"unsubscribed"`
		Properties   map[string]struct {
			Value any    `json:"value"`
			Type  string `json:"type"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &contact); err != nil || contact.Object != "contact" || contact.ID != steveID ||
		contact.Email != "steve@example.com" || contact.FirstName == nil || *contact.FirstName != "Steve" ||
		contact.LastName == nil || *contact.LastName != "Wozniak" || contact.Unsubscribed ||
		contact.Properties["company"].Value != "Acme" || contact.Properties["company"].Type != "string" {
		t.Fatalf("audience contact %+v (%v) raw %s", contact, err, rec.Body)
	}
	// Lookup also works by email path.
	rec = jsonRequest(t, r, "GET", "/resend/audiences/"+aud+"/contacts/steve@example.com", key, nil, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), steveID) {
		t.Fatalf("audience contact by email: %d %s", rec.Code, rec.Body)
	}
	// The same project contact can belong to a second audience.
	rec = jsonRequest(t, r, "POST", "/resend/audiences/"+secondAud+"/contacts", key, map[string]any{"email": "steve@example.com"}, nil)
	if rec.Code != http.StatusCreated || resendRefID(t, rec.Body.Bytes(), "contact") != steveID {
		t.Fatalf("add existing contact to second audience: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/resend/audiences/"+aud+"/contacts/"+steveID, key, map[string]any{
		"first_name": "Stevie", "unsubscribed": true,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("update audience contact: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/audiences/"+aud+"/contacts/"+steveID, key, nil, nil)
	var updatedAudienceContact struct {
		FirstName    *string `json:"first_name"`
		Unsubscribed bool    `json:"unsubscribed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &updatedAudienceContact); err != nil || updatedAudienceContact.FirstName == nil || *updatedAudienceContact.FirstName != "Stevie" || !updatedAudienceContact.Unsubscribed {
		t.Fatalf("updated audience contact %+v raw %s", updatedAudienceContact, rec.Body)
	}
	// The other audience's subscription is unaffected.
	rec = jsonRequest(t, r, "GET", "/resend/audiences/"+secondAud+"/contacts/"+steveID, key, nil, nil)
	if rec.Code != http.StatusOK || contains(rec.Body.String(), `"unsubscribed":true`) {
		t.Fatalf("second audience contact should stay subscribed: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/audiences/"+aud+"/contacts?limit=10", key, nil, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), `"unsubscribed":true`) || !contains(rec.Body.String(), steveID) {
		t.Fatalf("list audience contacts: %d %s", rec.Code, rec.Body)
	}
	// Removing from the audience keeps the global contact.
	rec = jsonRequest(t, r, "DELETE", "/resend/audiences/"+aud+"/contacts/"+steveID, key, nil, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), `"deleted":true`) {
		t.Fatalf("remove audience contact: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/audiences/"+aud+"/contacts/"+steveID, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("removed audience contact: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/contacts/"+steveID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("global contact after remove: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "DELETE", "/resend/audiences/"+aud, key, nil, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), `"deleted":true`) {
		t.Fatalf("delete audience: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/audiences/"+aud, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("deleted audience: %d %s", rec.Code, rec.Body)
	}

	// Contacts CRUD with topics attached.
	rec = jsonRequest(t, r, "POST", "/resend/contacts", key, map[string]any{
		"email": "ada@example.com", "first_name": "Ada", "last_name": "Lovelace",
		"unsubscribed": false,
		"properties":   map[string]any{"company": "Analytical", "tier": 2, "active": true},
		"topics":       []map[string]any{{"id": secondAud, "subscription": "opt_in"}},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create contact: %d %s", rec.Code, rec.Body)
	}
	adaID := resendRefID(t, rec.Body.Bytes(), "contact")
	rec = jsonRequest(t, r, "POST", "/resend/contacts", key, map[string]any{"email": "ada@example.com"}, nil)
	if rec.Code != http.StatusConflict || resendErr(t, rec.Body.Bytes()).Name != "contact_exists" {
		t.Fatalf("duplicate contact: %d %s", rec.Code, rec.Body)
	}
	// The opt_in topic subscription is visible through the audience route.
	rec = jsonRequest(t, r, "GET", "/resend/audiences/"+secondAud+"/contacts/"+adaID, key, nil, nil)
	if rec.Code != http.StatusOK || contains(rec.Body.String(), `"unsubscribed":true`) {
		t.Fatalf("contact from topics opt_in: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/contacts/"+adaID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get contact: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &contact); err != nil || contact.FirstName == nil || *contact.FirstName != "Ada" ||
		contact.Properties["company"].Value != "Analytical" || contact.Properties["company"].Type != "string" ||
		contact.Properties["tier"].Value != float64(2) || contact.Properties["tier"].Type != "number" ||
		contact.Properties["active"].Value != true || contact.Properties["active"].Type != "boolean" {
		t.Fatalf("created contact %+v raw %s", contact, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/contacts/ada@example.com", key, nil, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), adaID) {
		t.Fatalf("get contact by email: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/resend/contacts/"+adaID, key, map[string]any{
		"first_name": "Augusta", "unsubscribed": true,
		"properties": map[string]any{"company": "Engine", "tier": nil},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("update contact: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/contacts/"+adaID, key, nil, nil)
	contact = struct {
		Object       string  `json:"object"`
		ID           string  `json:"id"`
		Email        string  `json:"email"`
		FirstName    *string `json:"first_name"`
		LastName     *string `json:"last_name"`
		Unsubscribed bool    `json:"unsubscribed"`
		Properties   map[string]struct {
			Value any    `json:"value"`
			Type  string `json:"type"`
		} `json:"properties"`
	}{}
	if err := json.Unmarshal(rec.Body.Bytes(), &contact); err != nil || contact.FirstName == nil || *contact.FirstName != "Augusta" ||
		!contact.Unsubscribed || contact.Properties["company"].Value != "Engine" {
		t.Fatalf("updated contact %+v raw %s", contact, rec.Body)
	}
	if _, ok := contact.Properties["tier"]; ok {
		t.Fatalf("null property should clear tier: %s", rec.Body)
	}
	// Segment filtering evaluates herald's dynamic segment definition.
	rec = jsonRequest(t, r, "POST", "/v1/segments", key, map[string]any{
		"name": "Structured", "definition": map[string]any{"email_contains": "structured"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create segment: %d %s", rec.Code, rec.Body)
	}
	var seg struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &seg); err != nil || seg.ID == "" {
		t.Fatalf("segment response %q", rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/resend/contacts", key, map[string]any{"email": "structured@example.com"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("second contact: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/contacts?limit=1", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list contacts: %d %s", rec.Code, rec.Body)
	}
	var clist struct {
		Object  string `json:"object"`
		HasMore bool   `json:"has_more"`
		Data    []struct {
			ID     string `json:"id"`
			Email  string `json:"email"`
			Object string `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &clist); err != nil || clist.Object != "list" || len(clist.Data) != 1 || !clist.HasMore || clist.Data[0].Object != "" {
		t.Fatalf("contact list %+v raw %s", clist, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/contacts?segment_id="+seg.ID, key, nil, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), "structured@example.com") || contains(rec.Body.String(), "ada@example.com") {
		t.Fatalf("segment-filtered contacts: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/contacts?segment_id=sg_missing", key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing segment filter: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "DELETE", "/resend/contacts/"+adaID, key, nil, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), `"contact":"`+adaID+`"`) || !contains(rec.Body.String(), `"deleted":true`) {
		t.Fatalf("delete contact: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/contacts/"+adaID, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("deleted contact: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "DELETE", "/resend/contacts/"+adaID, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete missing contact: %d %s", rec.Code, rec.Body)
	}
}

func TestResendAudienceUnsupportedIsolationAndScopes(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	rec := jsonRequest(t, r, "POST", "/resend/audiences", key, map[string]any{"name": "List"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("seed audience: %d %s", rec.Code, rec.Body)
	}
	aud := resendRefID(t, rec.Body.Bytes(), "audience")
	rec = jsonRequest(t, r, "POST", "/resend/audiences/"+aud+"/contacts", key, map[string]any{"email": "x@example.com"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("seed contact: %d %s", rec.Code, rec.Body)
	}
	cid := resendRefID(t, rec.Body.Bytes(), "contact")

	// Resend-only segment assignment on contacts is rejected, not dropped.
	for _, req := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/resend/contacts", map[string]any{"email": "a@example.com", "segments": []map[string]string{{"id": "sg_1"}}}},
		{"PATCH", "/resend/contacts/" + cid, map[string]any{"segments": []map[string]string{{"id": "sg_1"}}}},
		{"PATCH", "/resend/audiences/" + aud + "/contacts/" + cid, map[string]any{"segments": []map[string]string{{"id": "sg_1"}}}},
	} {
		rec = jsonRequest(t, r, req.method, req.path, key, req.body, nil)
		if rec.Code != http.StatusUnprocessableEntity || resendErr(t, rec.Body.Bytes()).Name != "unsupported_option" {
			t.Fatalf("segments %s %s: %d %s", req.method, req.path, rec.Code, rec.Body)
		}
	}
	for _, body := range []map[string]any{
		{"email": "bad@example.com", "properties": map[string]any{"obj": map[string]any{"nested": true}}},
		{"email": "bad@example.com", "first_name": 42},
		{"email": "bad@example.com", "topics": []map[string]any{{"id": "top_missing", "subscription": "opt_in"}}},
		{"email": "bad@example.com", "topics": []map[string]any{{"id": aud, "subscription": "maybe"}}},
	} {
		rec = jsonRequest(t, r, "POST", "/resend/contacts", key, body, nil)
		if rec.Code != http.StatusBadRequest || resendErr(t, rec.Body.Bytes()).Name != "invalid_request" {
			t.Fatalf("invalid contact %v: %d %s", body, rec.Code, rec.Body)
		}
	}
	rec = jsonRequest(t, r, "PATCH", "/resend/contacts/"+cid, key, map[string]any{}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty contact patch: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/resend/audiences/"+aud, key, map[string]any{"name": " Second "}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("normalized rename: %d %s", rec.Code, rec.Body)
	}

	// Cross-project access is a 404, and lists do not leak.
	_, _, otherKey, err := d.Store.CreateProject(context.Background(), "other-audience", "Other", []apikey.Scope{apikey.ContactsRead, apikey.ContactsWrite})
	if err != nil {
		t.Fatal(err)
	}
	for _, req := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/resend/audiences/" + aud, nil},
		{"PATCH", "/resend/audiences/" + aud, map[string]any{"name": "hacked"}},
		{"DELETE", "/resend/audiences/" + aud, nil},
		{"GET", "/resend/audiences/" + aud + "/contacts", nil},
		{"POST", "/resend/audiences/" + aud + "/contacts", map[string]any{"email": "y@example.com"}},
		{"GET", "/resend/contacts/" + cid, nil},
		{"PATCH", "/resend/contacts/" + cid, map[string]any{"unsubscribed": true}},
		{"DELETE", "/resend/contacts/" + cid, nil},
	} {
		rec = jsonRequest(t, r, req.method, req.path, otherKey, req.body, nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("cross-project %s %s: %d %s", req.method, req.path, rec.Code, rec.Body)
		}
	}
	rec = jsonRequest(t, r, "GET", "/resend/audiences", otherKey, nil, nil)
	if rec.Code != http.StatusOK || contains(rec.Body.String(), aud) {
		t.Fatalf("cross-project audiences: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/contacts", otherKey, nil, nil)
	if rec.Code != http.StatusOK || contains(rec.Body.String(), cid) {
		t.Fatalf("cross-project contacts: %d %s", rec.Code, rec.Body)
	}

	// A read-only contacts key can read but not mutate.
	readProject, _, readKey, err := d.Store.CreateProject(context.Background(), "read-audience", "Read", []apikey.Scope{apikey.ContactsRead})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.CreateTopic(context.Background(), readProject.ID, "Read list"); err != nil {
		t.Fatal(err)
	}
	for _, req := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/resend/audiences", nil},
		{"GET", "/resend/contacts", nil},
	} {
		rec = jsonRequest(t, r, req.method, req.path, readKey, req.body, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("read-only %s: %d %s", req.path, rec.Code, rec.Body)
		}
	}
	for _, req := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/resend/audiences", map[string]any{"name": "No"}},
		{"PATCH", "/resend/audiences/" + aud, map[string]any{"name": "No"}},
		{"DELETE", "/resend/audiences/" + aud, nil},
		{"POST", "/resend/audiences/" + aud + "/contacts", map[string]any{"email": "no@example.com"}},
		{"POST", "/resend/contacts", map[string]any{"email": "no@example.com"}},
		{"PATCH", "/resend/contacts/" + cid, map[string]any{"unsubscribed": true}},
		{"DELETE", "/resend/contacts/" + cid, nil},
	} {
		rec = jsonRequest(t, r, req.method, req.path, readKey, req.body, nil)
		if rec.Code != http.StatusForbidden || resendErr(t, rec.Body.Bytes()).Name != "forbidden" {
			t.Fatalf("read-only %s %s: %d %s", req.method, req.path, rec.Code, rec.Body)
		}
	}
}
