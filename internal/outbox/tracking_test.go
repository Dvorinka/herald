package outbox

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/optintoken"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestApplyTracking(t *testing.T) {
	ctx := context.Background()
	st := store.New(testdb.New(t))
	proj, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	var key secret.Key
	for i := range key {
		key[i] = byte(i + 1)
	}
	w := NewWorker(st, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), key, "", "https://mail.example.com")
	htmlIn := `<html><body><a href="https://example.com/a">x</a> <a href='https://example.com/b'>y</a></body></html>`
	e := store.Email{ID: "em_x", ProjectID: proj.ID, HTML: &htmlIn, Headers: map[string]string{}}

	// Tracking off by default: untouched.
	out := w.applyTracking(ctx, e)
	if out.HTML == nil || *out.HTML != htmlIn {
		t.Fatalf("disabled tracking mutated html: %v", out.HTML)
	}

	if err := st.SetTrackingEnabled(ctx, proj.ID, true, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	out = w.applyTracking(ctx, e)
	if out.HTML == nil {
		t.Fatal("html nil after tracking")
	}
	got := *out.HTML
	if strings.Count(got, "https://mail.example.com/t/c/") != 2 {
		t.Fatalf("click rewrites: %s", got)
	}
	if !strings.Contains(got, "https://mail.example.com/t/o/") || strings.Index(got, "/t/o/") > strings.Index(got, "</body>") {
		t.Fatalf("pixel placement: %s", got)
	}
	// The click token round-trips to the original URL.
	seg := got[strings.Index(got, "/t/c/")+len("/t/c/"):]
	seg = strings.FieldsFunc(seg, func(r rune) bool { return r == '"' || r == '\'' })[0]
	sub := secret.DeriveSubkey(key, "optintoken")
	claims, err := optintoken.Parse(sub[:], seg)
	if err != nil || claims.Purpose != optintoken.PurposeClick || claims.URL != "https://example.com/a" || claims.EmailID != "em_x" {
		t.Fatalf("click claims %+v %v", claims, err)
	}

	// Per-message opt-out: header stripped, html untouched.
	e2 := store.Email{ID: "em_y", ProjectID: proj.ID, HTML: &htmlIn,
		Headers: map[string]string{"X-Herald-No-Track": "1", "X-Other": "keep"}}
	out = w.applyTracking(ctx, e2)
	if out.HTML == nil || *out.HTML != htmlIn {
		t.Fatalf("opt-out mutated html")
	}
	if _, present := out.Headers["X-Herald-No-Track"]; present {
		t.Fatalf("opt-out header leaked: %v", out.Headers)
	}
	if out.Headers["X-Other"] != "keep" {
		t.Fatalf("other header lost: %v", out.Headers)
	}
	// The stored email's headers map must not be mutated in place.
	if _, present := e2.Headers["X-Herald-No-Track"]; !present {
		t.Fatalf("caller's headers mutated")
	}
}

// TestApplyTrackingCustomDomain proves a verified per-project tracking
// domain replaces the instance host in rewritten links, and that pending
// or failed domains silently fall back to the instance host.
func TestApplyTrackingCustomDomain(t *testing.T) {
	ctx := context.Background()
	st := store.New(testdb.New(t))
	proj, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	var key secret.Key
	for i := range key {
		key[i] = byte(i + 1)
	}
	w := NewWorker(st, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), key, "", "https://mail.example.com")
	htmlIn := `<html><body><a href="https://example.com/a">x</a></body></html>`
	e := store.Email{ID: "em_x", ProjectID: proj.ID, HTML: &htmlIn, Headers: map[string]string{}}
	if err := st.SetTrackingEnabled(ctx, proj.ID, true, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	domain := "track.example.com"
	if err := st.SetTrackingDomain(ctx, proj.ID, &domain, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	// Pending (never checked): instance host.
	out := w.applyTracking(ctx, e)
	if out.HTML == nil || !strings.Contains(*out.HTML, "https://mail.example.com/t/c/") || !strings.Contains(*out.HTML, "https://mail.example.com/t/o/") {
		t.Fatalf("pending domain should fall back to instance host: %v", out.HTML)
	}
	// Verified: custom host, same /t/c/ and /t/o/ token formats.
	if err := st.MarkTrackingDomainChecked(ctx, proj.ID, "verified"); err != nil {
		t.Fatal(err)
	}
	out = w.applyTracking(ctx, e)
	if out.HTML == nil {
		t.Fatal("html nil after tracking")
	}
	got := *out.HTML
	if strings.Count(got, "https://track.example.com/t/c/") != 1 || !strings.Contains(got, "https://track.example.com/t/o/") {
		t.Fatalf("verified domain links: %s", got)
	}
	if strings.Contains(got, "mail.example.com/t/") {
		t.Fatalf("verified domain still used instance host: %s", got)
	}
	seg := got[strings.Index(got, "/t/c/")+len("/t/c/"):]
	seg = strings.FieldsFunc(seg, func(r rune) bool { return r == '"' || r == '\'' })[0]
	sub := secret.DeriveSubkey(key, "optintoken")
	claims, err := optintoken.Parse(sub[:], seg)
	if err != nil || claims.Purpose != optintoken.PurposeClick || claims.URL != "https://example.com/a" || claims.EmailID != "em_x" {
		t.Fatalf("click claims %+v %v", claims, err)
	}
	// Failed check: back to the instance host.
	if err := st.MarkTrackingDomainChecked(ctx, proj.ID, "failed"); err != nil {
		t.Fatal(err)
	}
	out = w.applyTracking(ctx, e)
	if out.HTML == nil || !strings.Contains(*out.HTML, "https://mail.example.com/t/c/") {
		t.Fatalf("failed domain should fall back to instance host: %v", out.HTML)
	}
}
