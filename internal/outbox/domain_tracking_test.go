package outbox

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestApplyTrackingPerDomainOverride(t *testing.T) {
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
	// Project tracking off, but example.com opts into opens.
	dom, err := st.CreateDomain(ctx, proj.ID, "example.com", nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	open := true
	if _, err := st.SetDomainTracking(ctx, proj.ID, dom.ID, store.DomainTrackingValues{Open: &open}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	htmlIn := `<html><body><a href="https://example.com/a">x</a></body></html>`
	e := store.Email{ID: "em_dom", ProjectID: proj.ID, Sender: "News <news@example.com>", HTML: &htmlIn, Headers: map[string]string{}}
	out := w.applyTracking(ctx, e)
	if strings.Count(*out.HTML, "/t/o/") != 1 || strings.Contains(*out.HTML, "/t/c/") {
		t.Fatalf("domain override output: %s", *out.HTML)
	}
	e2 := store.Email{ID: "em_other", ProjectID: proj.ID, Sender: "news@other.com", HTML: &htmlIn, Headers: map[string]string{}}
	out = w.applyTracking(ctx, e2)
	if *out.HTML != htmlIn {
		t.Fatalf("other domain should inherit project off: %s", *out.HTML)
	}
}
