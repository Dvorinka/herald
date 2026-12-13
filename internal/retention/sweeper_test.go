package retention

import (
	"context"
	"crypto/sha256"
	"io"
	"log/slog"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// TestSweeperSkipsWhenAnotherReplicaHoldsTheLock proves the nightly
// sweep is claimed across replicas: while one store holds the sweep
// advisory lock, a second sweeper's pass is a no-op; after release the
// same pass sweeps.
func TestSweeperSkipsWhenAnotherReplicaHoldsTheLock(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	p, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetRetention(ctx, p.ID, store.Retention{InboundDays: 0, OutboundDays: 0}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	raw := []byte("Subject: hi\r\n\r\nbody")
	sha := sha256.Sum256(raw)
	in, _, err := st.StoreInboundRaw(ctx, p.ID, "push", []string{"in@x.test"}, raw, sha[:], sha[:], nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	rawPresent := func() bool {
		t.Helper()
		var present bool
		if err := pool.QueryRow(ctx, `SELECT raw IS NOT NULL FROM inbound_messages WHERE id = $1`, in.ID).Scan(&present); err != nil {
			t.Fatal(err)
		}
		return present
	}

	release, locked, err := st.TryAdvisoryLock(ctx, "herald.retention-sweep")
	if err != nil || !locked {
		t.Fatalf("hold sweep lock: locked=%v err=%v", locked, err)
	}
	sweeper := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	sweeper.once(ctx)
	if !rawPresent() {
		t.Fatal("sweep ran while another replica held the lock")
	}

	release()
	sweeper.once(ctx)
	if rawPresent() {
		t.Fatal("sweep did not run after the lock was released")
	}
}
