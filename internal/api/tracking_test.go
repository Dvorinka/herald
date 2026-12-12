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
