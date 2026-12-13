package store_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// secondPool opens a separate pool on the same scratch database: the
// in-test stand-in for a second herald process (its own connections,
// same Postgres). There is no cheaper honest equivalent — multi-replica
// safety is a property of the database, not of the process.
func secondPool(t *testing.T, pool *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	other, err := pgxpool.NewWithConfig(context.Background(), pool.Config())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Close)
	return other
}

// TestHAReplicaAdvisoryLockExcludesSecondStore proves the periodic-task
// claim the retention sweeper and domain health checker rely on: one
// store holds the named lock, a second store's try fails, and releasing
// makes it acquirable again.
func TestHAReplicaAdvisoryLockExcludesSecondStore(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	a := store.New(pool)
	b := store.New(secondPool(t, pool))

	release, locked, err := a.TryAdvisoryLock(ctx, "herald.test-lock")
	if err != nil || !locked {
		t.Fatalf("first lock: locked=%v err=%v", locked, err)
	}
	releaseB, lockedB, err := b.TryAdvisoryLock(ctx, "herald.test-lock")
	if err != nil {
		t.Fatal(err)
	}
	if lockedB || releaseB != nil {
		t.Fatalf("second lock while held: locked=%v release=%v, want false/nil", lockedB, releaseB != nil)
	}
	// A different key is independent.
	releaseOther, lockedOther, err := b.TryAdvisoryLock(ctx, "herald.test-lock-other")
	if err != nil || !lockedOther {
		t.Fatalf("other key: locked=%v err=%v", lockedOther, err)
	}
	releaseOther()
	releaseOther() // release is idempotent

	release()
	releaseB2, lockedB2, err := b.TryAdvisoryLock(ctx, "herald.test-lock")
	if err != nil || !lockedB2 {
		t.Fatalf("lock after release: locked=%v err=%v", lockedB2, err)
	}
	releaseB2()
}

// TestHAReplicaRateLimitSharedAcrossStores proves the PG token bucket is
// a single shared budget: two stores (two replicas) racing 20 requests
// against a 5/minute key bucket allow exactly 5 in total, never 5 each.
func TestHAReplicaRateLimitSharedAcrossStores(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	a := store.New(pool)
	b := store.New(secondPool(t, pool))

	p, _, _, err := a.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	const limit = 5
	const racers = 20
	var wg sync.WaitGroup
	var mu sync.Mutex
	allowed := 0
	start := make(chan struct{})
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			st := a
			if i%2 == 1 {
				st = b
			}
			ok, _, err := st.AllowRate(ctx, p.ID, "key-1", store.RateLimit{KeyPerMinute: limit})
			if err != nil {
				t.Error(err)
				return
			}
			if ok {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if allowed != limit {
		t.Fatalf("allowed across two replicas = %d, want exactly %d (one shared bucket)", allowed, limit)
	}
}

// TestHAReplicaLoginThrottleSharedAcrossStores proves the sign-in
// throttle is one budget across replicas: two stores racing attempts
// against a limit of 3 allow exactly 3 in total (a per-process counter
// would allow 3 per replica).
func TestHAReplicaLoginThrottleSharedAcrossStores(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	a := store.New(pool)
	b := store.New(secondPool(t, pool))

	const limit = 3
	const racers = 12
	var wg sync.WaitGroup
	var mu sync.Mutex
	allowed := 0
	start := make(chan struct{})
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			st := a
			if i%2 == 1 {
				st = b
			}
			ok, _, err := st.AllowAttempt(ctx, "email:replica@x.test", limit, time.Minute)
			if err != nil {
				t.Error(err)
				return
			}
			if ok {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if allowed != limit {
		t.Fatalf("allowed across two replicas = %d, want exactly %d (one shared throttle)", allowed, limit)
	}
}
