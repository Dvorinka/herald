package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/optintoken"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestTrackingSettingsAndEndpoints(t *testing.T) {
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

	rec := jsonRequest(t, r, "GET", "/v1/settings/tracking", key, nil, nil)
	if rec.Code != http.StatusOK || mustJSON[trackingSettings](t, rec.Body.Bytes()).TrackingEnabled {
		t.Fatalf("default tracking: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/settings/tracking", key, map[string]any{"tracking_enabled": true}, nil)
	if rec.Code != http.StatusOK || !mustJSON[trackingSettings](t, rec.Body.Bytes()).TrackingEnabled {
		t.Fatalf("enable tracking: %d %s", rec.Code, rec.Body)
	}

	// An email to attribute hits to.
	em, _, err := d.Store.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: proj.ID, Sender: "news@example.com", Subject: "Hi",
		To: []string{"ada@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}

	openTok := optintoken.Mint(sk[:], time.Hour, optintoken.Claims{
		Purpose: optintoken.PurposeOpen, ProjectID: proj.ID, EmailID: em.ID,
	})
	req := httptest.NewRequest("GET", "/t/o/"+openTok+".gif", nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh) Safari/605")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/gif" {
		t.Fatalf("open pixel: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	req = httptest.NewRequest("GET", "/t/o/"+openTok+".gif", nil)
	req.Header.Set("User-Agent", "GoogleImageProxy bot")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("bot pixel: %d", w.Code)
	}

	clickTok := optintoken.Mint(sk[:], time.Hour, optintoken.Claims{
		Purpose: optintoken.PurposeClick, ProjectID: proj.ID, EmailID: em.ID, URL: "https://example.com/landing",
	})
	req = httptest.NewRequest("GET", "/t/c/"+clickTok, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 Safari")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "https://example.com/landing" {
		t.Fatalf("click redirect: %d %q", w.Code, w.Header().Get("Location"))
	}

	events, _, err := d.Store.ListEvents(ctx, proj.ID, em.ID, "", "", 50)
	if err != nil {
		t.Fatal(err)
	}
	var opens, clicks int
	var botOpen *bool
	for _, e := range events {
		switch e.Type {
		case "email.opened":
			opens++
			if b, ok := e.Data["bot"].(bool); ok && b {
				botOpen = &b
			}
		case "email.clicked":
			clicks++
		}
	}
	if opens != 2 || botOpen == nil || clicks != 1 {
		t.Fatalf("opens %d bot %v clicks %d (events %v)", opens, botOpen, clicks, events)
	}
	// Garbage token: pixel still serves (never break mail clients), click 400s.
	req = httptest.NewRequest("GET", "/t/o/garbage.gif", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("bad pixel token: %d", w.Code)
	}
	req = httptest.NewRequest("GET", "/t/c/garbage", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad click token: %d", w.Code)
	}
}

// TestTrackingCustomDomain covers the per-project custom tracking domain:
// hostname validation, CNAME verification state transitions against a fake
// resolver, and the pixel/click endpoints answering on the custom Host
// (the project comes from the signed token, never the Host header).
func TestTrackingCustomDomain(t *testing.T) {
	ctx := context.Background()
	sk := testSecretKey()
	d := deps(testdb.New(t))
	d.SecretKey = sk
	d.PublicURL = "https://mail.example.com"
	cname := "mail.example.com."
	var cnameErr error
	d.LookupCNAME = func(_ context.Context, _ string) (string, error) {
		return cname, cnameErr
	}
	proj, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	// Bad hostname: 400.
	rec := jsonRequest(t, r, "PATCH", "/v1/settings/tracking", key, map[string]any{"tracking_domain": "not a host!"}, nil)
	if rec.Code != http.StatusBadRequest || mustJSON[errorBody](t, rec.Body.Bytes()).Error.Code != "invalid_tracking_domain" {
		t.Fatalf("bad tracking domain: %d %s", rec.Code, rec.Body)
	}
	// Verify with nothing set: 422.
	rec = jsonRequest(t, r, "POST", "/v1/settings/tracking/verify", key, nil, nil)
	if rec.Code != http.StatusUnprocessableEntity || mustJSON[errorBody](t, rec.Body.Bytes()).Error.Code != "tracking_domain_not_set" {
		t.Fatalf("verify unset domain: %d %s", rec.Code, rec.Body)
	}
	// Set the domain: pending, with the CNAME target surfaced.
	rec = jsonRequest(t, r, "PATCH", "/v1/settings/tracking", key, map[string]any{"tracking_enabled": true, "tracking_domain": "track.example.com"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("set tracking domain: %d %s", rec.Code, rec.Body)
	}
	ts := mustJSON[trackingSettings](t, rec.Body.Bytes())
	if ts.TrackingDomain == nil || *ts.TrackingDomain != "track.example.com" || ts.TrackingDomainStatus != "pending" || ts.TrackingTargetHost == nil || *ts.TrackingTargetHost != "mail.example.com" {
		t.Fatalf("pending tracking settings: %+v (%s)", ts, rec.Body)
	}
	// A resolver outage changes nothing (still pending).
	cnameErr = errors.New("resolver down")
	rec = jsonRequest(t, r, "POST", "/v1/settings/tracking/verify", key, nil, nil)
	if rec.Code != http.StatusOK || mustJSON[trackingSettings](t, rec.Body.Bytes()).TrackingDomainStatus != "pending" {
		t.Fatalf("verify during outage: %d %s", rec.Code, rec.Body)
	}
	// CNAME elsewhere: failed. CNAME at the target: verified.
	cnameErr = nil
	cname = "elsewhere.example.net."
	rec = jsonRequest(t, r, "POST", "/v1/settings/tracking/verify", key, nil, nil)
	if rec.Code != http.StatusOK || mustJSON[trackingSettings](t, rec.Body.Bytes()).TrackingDomainStatus != "failed" {
		t.Fatalf("verify mismatched cname: %d %s", rec.Code, rec.Body)
	}
	cname = "mail.example.com."
	rec = jsonRequest(t, r, "POST", "/v1/settings/tracking/verify", key, nil, nil)
	ts = mustJSON[trackingSettings](t, rec.Body.Bytes())
	if rec.Code != http.StatusOK || ts.TrackingDomainStatus != "verified" || ts.TrackingDomainCheckedAt == nil {
		t.Fatalf("verify matching cname: %d %s", rec.Code, rec.Body)
	}
	// Re-saving the same domain keeps the verified state; clearing unsets.
	rec = jsonRequest(t, r, "PATCH", "/v1/settings/tracking", key, map[string]any{"tracking_domain": "track.example.com"}, nil)
	if mustJSON[trackingSettings](t, rec.Body.Bytes()).TrackingDomainStatus != "verified" {
		t.Fatalf("re-saving same domain should keep verified: %s", rec.Body)
	}

	// Pixel and click on the custom Host resolve the same project/token.
	em, _, err := d.Store.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: proj.ID, Sender: "news@example.com", Subject: "Hi",
		To: []string{"ada@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	openTok := optintoken.Mint(sk[:], time.Hour, optintoken.Claims{
		Purpose: optintoken.PurposeOpen, ProjectID: proj.ID, EmailID: em.ID,
	})
	req := httptest.NewRequest("GET", "/t/o/"+openTok+".gif", nil)
	req.Host = "track.example.com"
	req.Header.Set("User-Agent", "Mozilla/5.0 Safari")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("pixel on custom host: %d", w.Code)
	}
	clickTok := optintoken.Mint(sk[:], time.Hour, optintoken.Claims{
		Purpose: optintoken.PurposeClick, ProjectID: proj.ID, EmailID: em.ID, URL: "https://example.com/landing",
	})
	req = httptest.NewRequest("GET", "/t/c/"+clickTok, nil)
	req.Host = "track.example.com"
	req.Header.Set("User-Agent", "Mozilla/5.0 Safari")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "https://example.com/landing" {
		t.Fatalf("click on custom host: %d %q", w.Code, w.Header().Get("Location"))
	}
	events, _, err := d.Store.ListEvents(ctx, proj.ID, em.ID, "", "", 50)
	if err != nil {
		t.Fatal(err)
	}
	var opens, clicks int
	for _, e := range events {
		switch e.Type {
		case "email.opened":
			opens++
		case "email.clicked":
			clicks++
		}
	}
	if opens != 1 || clicks != 1 {
		t.Fatalf("custom-host opens %d clicks %d (events %v)", opens, clicks, events)
	}

	// Clearing the domain returns to unset; a not-found CNAME then fails.
	rec = jsonRequest(t, r, "PATCH", "/v1/settings/tracking", key, map[string]any{"tracking_domain": nil}, nil)
	ts = mustJSON[trackingSettings](t, rec.Body.Bytes())
	if ts.TrackingDomain != nil || ts.TrackingDomainStatus != "unset" {
		t.Fatalf("cleared tracking domain: %+v", ts)
	}
	other := "gone.example.com"
	if err := d.Store.SetTrackingDomain(ctx, proj.ID, &other, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	cnameErr = &net.DNSError{IsNotFound: true}
	rec = jsonRequest(t, r, "POST", "/v1/settings/tracking/verify", key, nil, nil)
	if mustJSON[trackingSettings](t, rec.Body.Bytes()).TrackingDomainStatus != "failed" {
		t.Fatalf("verify not-found cname: %s", rec.Body)
	}
}
