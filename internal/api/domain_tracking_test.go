package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestDomainTrackingOverridesAndCAA(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	d.PublicURL = "https://mail.example.com"
	d.LookupCNAME = func(context.Context, string) (string, error) { return "mail.example.com.", nil }
	d.LookupCAA = func(context.Context, string) ([]string, error) { return []string{"0 issue letsencrypt.org"}, nil }
	proj, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	dom, err := d.Store.CreateDomain(ctx, proj.ID, "example.com", nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec := jsonRequest(t, r, "GET", "/v1/domains/"+dom.ID+"/tracking", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get domain tracking: %d %s", rec.Code, rec.Body)
	}
	got := mustJSON[domainTrackingSettings](t, rec.Body.Bytes())
	if got.TrackingOpen != nil || got.TrackingClick != nil || got.TrackingDomainStatus != "unset" {
		t.Fatalf("default domain tracking: %+v", got)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/domains/"+dom.ID+"/tracking", key, map[string]any{
		"tracking_click": true, "tracking_domain": "track.example.com",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch domain tracking: %d %s", rec.Code, rec.Body)
	}
	got = mustJSON[domainTrackingSettings](t, rec.Body.Bytes())
	if got.TrackingClick == nil || !*got.TrackingClick || got.TrackingDomain == nil || *got.TrackingDomain != "track.example.com" || got.TrackingDomainStatus != "pending" {
		t.Fatalf("patched domain tracking: %+v", got)
	}
	if len(got.TrackingDomainCAA) != 1 || got.TrackingDomainCAA[0] != "0 issue letsencrypt.org" {
		t.Fatalf("caa: %+v", got.TrackingDomainCAA)
	}
	rec = jsonRequest(t, r, "POST", "/v1/domains/"+dom.ID+"/tracking/verify", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("verify domain tracking: %d %s", rec.Code, rec.Body)
	}
	got = mustJSON[domainTrackingSettings](t, rec.Body.Bytes())
	if got.TrackingDomainStatus != "verified" || got.TrackingDomainCheckedAt == nil {
		t.Fatalf("verified domain tracking: %+v", got)
	}
	// Null clears the override back to the project setting.
	rec = jsonRequest(t, r, "PATCH", "/v1/domains/"+dom.ID+"/tracking", key, map[string]any{
		"tracking_click": nil, "tracking_domain": nil,
	}, nil)
	got = mustJSON[domainTrackingSettings](t, rec.Body.Bytes())
	if got.TrackingClick != nil || got.TrackingDomain != nil || got.TrackingDomainStatus != "unset" {
		t.Fatalf("cleared domain tracking: %+v", got)
	}
	rec = jsonRequest(t, r, "POST", "/v1/domains/"+dom.ID+"/tracking/verify", key, nil, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("verify without domain: %d %s", rec.Code, rec.Body)
	}
}

func TestProjectTrackingVerifyIncludesCAA(t *testing.T) {
	d := deps(testdb.New(t))
	d.PublicURL = "https://mail.example.com"
	d.LookupCNAME = func(context.Context, string) (string, error) { return "mail.example.com.", nil }
	d.LookupCAA = func(context.Context, string) ([]string, error) { return []string{"0 issue letsencrypt.org"}, nil }
	key := projectAndKey(t, d)
	r := New(d)
	rec := jsonRequest(t, r, "PATCH", "/v1/settings/tracking", key, map[string]any{"tracking_click": true, "tracking_domain": "track.example.com"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("set tracking domain: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/settings/tracking/verify", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("verify: %d %s", rec.Code, rec.Body)
	}
	ts := mustJSON[trackingSettings](t, rec.Body.Bytes())
	if ts.TrackingDomainStatus != "verified" || len(ts.TrackingDomainCAA) != 1 || ts.TrackingDomainCAA[0] != "0 issue letsencrypt.org" {
		t.Fatalf("project verify caa: %+v", ts)
	}
}
