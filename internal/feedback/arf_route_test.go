package feedback

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestProcessARFSuppressesReporter(t *testing.T) {
	ctx := context.Background()
	st := store.New(testdb.New(t))
	proj, _, _, err := st.CreateProject(ctx, "arf-test", "ARF Test", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(st, slog.New(slog.NewTextHandler(io.Discard, nil)), 3, secret.Key{}, "")

	if err := svc.ProcessARF(ctx, proj.ID, []byte(abuseARF)); err != nil {
		t.Fatal(err)
	}
	sup, err := st.SuppressedAddresses(ctx, proj.ID, []string{"victim@isp.example"})
	if err != nil {
		t.Fatal(err)
	}
	got := sup["victim@isp.example"]
	if got.Type != "complaint" {
		t.Fatalf("suppression = %+v, want complaint for victim@isp.example", got)
	}
	// Idempotent: a second identical report is not an error.
	if err := svc.ProcessARF(ctx, proj.ID, []byte(abuseARF)); err != nil {
		t.Fatalf("second ProcessARF: %v", err)
	}
	// Ordinary mail is a no-op.
	if err := svc.ProcessARF(ctx, proj.ID, []byte("From: a@example.com\r\nTo: b@example.com\r\nSubject: hi\r\n\r\nhello\r\n")); err != nil {
		t.Fatal(err)
	}
	sup, err = st.SuppressedAddresses(ctx, proj.ID, []string{"b@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sup) != 0 {
		t.Fatalf("ordinary mail suppressed %+v", sup)
	}
}
