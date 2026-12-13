package domainhealth

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// TestCheckerSkipsWhenAnotherReplicaHoldsTheLock proves the daily
// check is claimed across replicas: while the check lock is held, a
// second checker's pass writes no snapshot; after release it does.
func TestCheckerSkipsWhenAnotherReplicaHoldsTheLock(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	p, _, _, err := st.CreateProject(ctx, "acme", "Acme Inc", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	publicKey := "test-public-key"
	d, err := st.CreateDomain(ctx, p.ID, "mail.acme.test", nil, nil, nil, []byte("sealed"), &publicKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkDomainChecked(ctx, d.ID, "verified"); err != nil {
		t.Fatal(err)
	}
	resolver := &fakeResolver{values: map[string][]string{
		"mail.acme.test":                   {"v=spf1 mx ~all"},
		"herald._domainkey.mail.acme.test": {"v=DKIM1; k=rsa; p=test-public-key"},
	}}
	c := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "", resolver.lookup, resolver.blocklistResolver())
	snapshots := func() int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM domain_health_checks WHERE domain_id = $1`, d.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	release, locked, err := st.TryAdvisoryLock(ctx, "herald.domain-health-check")
	if err != nil || !locked {
		t.Fatalf("hold check lock: locked=%v err=%v", locked, err)
	}
	c.once(ctx)
	if got := snapshots(); got != 0 {
		t.Fatalf("snapshots while lock held = %d, want 0", got)
	}

	release()
	c.once(ctx)
	if got := snapshots(); got != 1 {
		t.Fatalf("snapshots after release = %d, want 1", got)
	}
}
