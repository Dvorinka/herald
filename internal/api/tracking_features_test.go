package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/optintoken"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestContactConsentsAPI(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	projID := projectAndKeyProject(t, d, key)
	r := New(d)
	contact, err := d.Store.CreateContact(ctx, projID, "ada@example.com", nil, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}

	rec := jsonRequest(t, r, "GET", "/v1/contacts/"+contact.ID+"/consents", key, nil, nil)
	if rec.Code != http.StatusOK || mustJSON[struct{ Data []contactConsentJSON }](t, rec.Body.Bytes()).Data == nil {
		t.Fatalf("empty consents: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PUT", "/v1/contacts/"+contact.ID+"/consents", key, map[string]any{
		"consents": []map[string]any{
			{"purpose": "tracking.open", "status": "granted", "source": "web_form"},
			{"purpose": "tracking.click", "status": "refused", "source": "web_form"},
		},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("put consents: %d %s", rec.Code, rec.Body)
	}
	body := mustJSON[struct{ Data []contactConsentJSON }](t, rec.Body.Bytes())
	if len(body.Data) != 2 {
		t.Fatalf("consents len %d: %+v", len(body.Data), body.Data)
	}
	byPurpose := map[string]string{}
	for _, c := range body.Data {
		byPurpose[c.Purpose] = c.Status
	}
	if byPurpose["tracking.open"] != "granted" || byPurpose["tracking.click"] != "refused" {
		t.Fatalf("consents map: %v", byPurpose)
	}
	// A later decision wins.
	rec = jsonRequest(t, r, "PUT", "/v1/contacts/"+contact.ID+"/consents", key, map[string]any{
		"consents": []map[string]any{{"purpose": "tracking.click", "status": "granted", "source": "preference_center"}},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("update consent: %d %s", rec.Code, rec.Body)
	}
	body = mustJSON[struct{ Data []contactConsentJSON }](t, rec.Body.Bytes())
	for _, c := range body.Data {
		if c.Purpose == "tracking.click" && c.Status != "granted" {
			t.Fatalf("latest consent not applied: %+v", body.Data)
		}
	}
	var events int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM events WHERE project_id = $1 AND type = 'contact.consent_recorded'`, projID).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events != 3 {
		t.Fatalf("consent events = %d, want 3", events)
	}
	rec = jsonRequest(t, r, "PUT", "/v1/contacts/"+contact.ID+"/consents", key, map[string]any{
		"consents": []map[string]any{{"purpose": "not.a.purpose", "status": "granted"}},
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid purpose: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/contacts/ct_missing/consents", key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing contact: %d %s", rec.Code, rec.Body)
	}
}

func TestTrackingLinksResolutionAndStats(t *testing.T) {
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
	rec := jsonRequest(t, r, "PATCH", "/v1/settings/tracking", key, map[string]any{"tracking_click": true}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable click: %d %s", rec.Code, rec.Body)
	}
	em, _, err := d.Store.CreateEmail(ctx, store.CreateEmailInput{ProjectID: proj.ID, Sender: "news@example.com", Subject: "Hi", To: []string{"ada@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	link, err := d.Store.EnsureTrackingLink(ctx, proj.ID, "email", em.ID, "email", "https://example.com/real", "Buy")
	if err != nil {
		t.Fatal(err)
	}
	// The link row is authoritative even when the token's URL claim differs.
	tok := optintoken.Mint(sk[:], time.Hour, optintoken.Claims{
		Purpose: optintoken.PurposeClick, ProjectID: proj.ID, EmailID: em.ID,
		URL: "https://evil.example/wrong", LinkID: link.ID, Channel: "email",
	})
	req := httptest.NewRequest("GET", "/t/c/"+tok, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 Safari")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "https://example.com/real" {
		t.Fatalf("link-resolution redirect: %d %q", w.Code, w.Header().Get("Location"))
	}
	rec = jsonRequest(t, r, "GET", "/v1/tracking/links?message_id="+em.ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("link stats: %d %s", rec.Code, rec.Body)
	}
	stats := mustJSON[struct{ Data []trackingLinkStatJSON }](t, rec.Body.Bytes()).Data
	if len(stats) != 1 || stats[0].HumanClicks != 1 || stats[0].Clicks != 1 || stats[0].UniqueClicks != 1 || stats[0].Label != "Buy" {
		t.Fatalf("link stats: %+v", stats)
	}

	// SMS and push clicks record their own event type and subject type.
	for _, tc := range []struct {
		channel, subjectType, eventType, msgID string
	}{
		{"sms", "sms_message", "sms.clicked", "sms_msg1"},
		{"push", "push_message", "push.clicked", "psh_msg1"},
	} {
		l, err := d.Store.EnsureTrackingLink(ctx, proj.ID, tc.subjectType, tc.msgID, tc.channel, "https://example.com/"+tc.channel, "")
		if err != nil {
			t.Fatal(err)
		}
		tok := optintoken.Mint(sk[:], time.Hour, optintoken.Claims{
			Purpose: optintoken.PurposeClick, ProjectID: proj.ID, MessageID: tc.msgID,
			URL: "https://example.com/" + tc.channel, LinkID: l.ID, Channel: tc.channel,
		})
		req := httptest.NewRequest("GET", "/t/c/"+tok, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusFound || w.Header().Get("Location") != "https://example.com/"+tc.channel {
			t.Fatalf("%s click: %d %q", tc.channel, w.Code, w.Header().Get("Location"))
		}
		var n int
		if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM events WHERE project_id = $1 AND type = $2 AND subject_id = $3 AND subject_type = $4`, proj.ID, tc.eventType, tc.msgID, tc.subjectType).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("%s events = %d, want 1", tc.eventType, n)
		}
	}
}

func TestDeliverabilityReportsAPI(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	projID := projectAndKeyProject(t, d, key)
	r := New(d)
	payload := map[string]any{
		"domain": "example.com", "kind": "postmaster", "source": "csv_import",
		"period_start": "2026-12-01T00:00:00Z", "period_end": "2026-12-02T00:00:00Z",
		"summary": map[string]any{"spam_rate": 0.0012, "compliance": "pass"},
		"payload": map[string]any{"rows": 1},
	}
	rec := jsonRequest(t, r, "POST", "/v1/deliverability/reports", key, payload, nil)
	if rec.Code != http.StatusUnprocessableEntity || mustJSON[errorBody](t, rec.Body.Bytes()).Error.Code != "domain_not_registered" {
		t.Fatalf("unregistered domain: %d %s", rec.Code, rec.Body)
	}
	if _, err := d.Store.CreateDomain(ctx, projID, "example.com", nil, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "POST", "/v1/deliverability/reports", key, payload, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create report: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/deliverability/reports?domain=example.com&kind=postmaster", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list reports: %d %s", rec.Code, rec.Body)
	}
	reports := mustJSON[struct{ Data []deliverabilityReportJSON }](t, rec.Body.Bytes()).Data
	if len(reports) != 1 || reports[0].Domain != "example.com" || reports[0].Kind != "postmaster" {
		t.Fatalf("reports: %+v", reports)
	}
	rec = jsonRequest(t, r, "POST", "/v1/deliverability/reports", key, map[string]any{
		"domain": "example.com", "kind": "bogus", "period_start": "2026-12-01T00:00:00Z", "period_end": "2026-12-02T00:00:00Z",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad kind: %d %s", rec.Code, rec.Body)
	}
}
