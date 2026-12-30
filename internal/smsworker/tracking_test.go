package smsworker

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

func TestTrackedSMSBody(t *testing.T) {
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
	m := store.SMSMessage{ID: "sms_1", ProjectID: proj.ID, Body: "Open https://example.com/page."}
	out := w.trackedBody(ctx, m)
	if !strings.Contains(out, "https://mail.example.com/t/c/") || !strings.HasSuffix(out, ".") || strings.Contains(out, "https://example.com/page") {
		t.Fatalf("tracked body: %q", out)
	}
	seg := out[strings.Index(out, "/t/c/")+len("/t/c/"):]
	seg = strings.TrimSuffix(strings.TrimSuffix(seg, "."), " ")
	sub := secret.DeriveSubkey(key, "optintoken")
	claims, err := optintoken.Parse(sub[:], seg)
	if err != nil || claims.Channel != "sms" || claims.MessageID != "sms_1" || claims.LinkID == "" {
		t.Fatalf("sms token claims %+v err %v", claims, err)
	}
	if _, err := st.GetTrackingLink(ctx, proj.ID, claims.LinkID); err != nil {
		t.Fatalf("tracking link missing: %v", err)
	}
	// Tracking off: body untouched.
	if err := st.SetTrackingFlags(ctx, proj.ID, store.TrackingFlags{}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	if got := w.trackedBody(ctx, m); got != m.Body {
		t.Fatalf("tracking off changed body: %q", got)
	}
}
