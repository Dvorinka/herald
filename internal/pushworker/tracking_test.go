package pushworker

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

func TestTrackedPushURL(t *testing.T) {
	ctx := context.Background()
	st := store.New(testdb.New(t))
	proj, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetTrackingFlags(ctx, proj.ID, store.TrackingFlags{Click: true}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	var key secret.Key
	for i := range key {
		key[i] = byte(i + 1)
	}
	w := &Worker{store: st, secretKey: key, log: slog.New(slog.NewTextHandler(io.Discard, nil)), publicURL: "https://mail.example.com"}
	raw := "/inbox"
	m := store.PushMessage{ID: "psh_1", ProjectID: proj.ID, URL: &raw}
	out := w.trackedURL(ctx, m)
	if !strings.HasPrefix(out, "https://mail.example.com/t/c/") {
		t.Fatalf("tracked push url: %q", out)
	}
	tok := strings.TrimPrefix(out, "https://mail.example.com/t/c/")
	sub := secret.DeriveSubkey(key, "optintoken")
	claims, err := optintoken.Parse(sub[:], tok)
	if err != nil || claims.Channel != "push" || claims.MessageID != "psh_1" || claims.LinkID == "" || claims.URL != "https://mail.example.com/inbox" {
		t.Fatalf("push token claims %+v err %v", claims, err)
	}
	if _, err := st.GetTrackingLink(ctx, proj.ID, claims.LinkID); err != nil {
		t.Fatalf("tracking link missing: %v", err)
	}
	// Tracking off: URL unchanged.
	if err := st.SetTrackingFlags(ctx, proj.ID, store.TrackingFlags{}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	if got := w.trackedURL(ctx, m); got != raw {
		t.Fatalf("tracking off changed url: %q", got)
	}
}
