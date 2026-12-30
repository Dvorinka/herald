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

func TestApplyTrackingConsentGate(t *testing.T) {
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
	if err := st.SetTrackingFlags(ctx, proj.ID, store.TrackingFlags{Open: true, Click: true, RequireConsent: true}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	contact, err := st.CreateContact(ctx, proj.ID, "ada@example.com", nil, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	htmlIn := `<html><body><a href="https://example.com/a">x</a></body></html>`
	e := store.Email{
		ID: "em_consent", ProjectID: proj.ID, HTML: &htmlIn, Headers: map[string]string{},
		Recipients: []store.Recipient{{Kind: "to", Address: "ada@example.com"}},
	}
	// No consent recorded: nothing injected.
	out := w.applyTracking(ctx, e)
	if *out.HTML != htmlIn {
		t.Fatalf("tracked without consent: %s", *out.HTML)
	}
	for _, purpose := range []string{"tracking.open", "tracking.click"} {
		if _, err := st.RecordContactConsent(ctx, proj.ID, contact.ID, purpose, "granted", "web_form", nil, store.EventActor{}); err != nil {
			t.Fatal(err)
		}
	}
	out = w.applyTracking(ctx, e)
	got := *out.HTML
	if strings.Count(got, "/t/o/") != 1 || strings.Count(got, "/t/c/") != 1 {
		t.Fatalf("consented output missing tracking: %s", got)
	}
	// Single-recipient tokens carry the contact id for withdrawal checks.
	pixelAt := strings.Index(got, "/t/o/")
	if pixelAt < 0 {
		t.Fatalf("no pixel: %s", got)
	}
	rest := got[pixelAt+len("/t/o/"):]
	if end := strings.Index(rest, `.gif"`); end >= 0 {
		rest = rest[:end]
	}
	sub := secret.DeriveSubkey(key, "optintoken")
	claims, err := optintoken.Parse(sub[:], rest)
	if err != nil || claims.ContactID != contact.ID {
		t.Fatalf("open token claims %+v err %v, want contact %s", claims, err, contact.ID)
	}
	if _, err := st.RecordContactConsent(ctx, proj.ID, contact.ID, "tracking.click", "withdrawn", "preference_center", nil, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	out = w.applyTracking(ctx, e)
	got = *out.HTML
	if strings.Count(got, "/t/o/") != 1 || strings.Contains(got, "/t/c/") {
		t.Fatalf("withdrawn click consent still tracked: %s", got)
	}
}
