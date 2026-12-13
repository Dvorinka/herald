package store

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// TryAdvisoryLock takes a session-level Postgres advisory lock named by
// key (hashed with hashtext, the same idiom as the bootstrap and members
// locks) without blocking. It reports locked=false when some other
// session — by default another herald replica — already holds it, so the
// caller can skip periodic work (a nightly sweep, a daily health check)
// that only one replica should run per pass. The returned release
// unlocks and returns the connection to the pool; it is safe to call
// more than once, and if the process exits first Postgres drops the
// lock with the session. key is a fixed code-level string, never user
// input.
func (s *Store) TryAdvisoryLock(ctx context.Context, key string) (release func(), locked bool, err error) {
	conn, err := s.db.Acquire(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("acquire lock connection: %w", err)
	}
	var ok bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtext($1))`, key).Scan(&ok); err != nil {
		conn.Release()
		return nil, false, fmt.Errorf("take advisory lock %q: %w", key, err)
	}
	if !ok {
		conn.Release()
		return nil, false, nil
	}
	var once sync.Once
	release = func() {
		once.Do(func() {
			// The caller's context may already be cancelled (shutdown);
			// unlock on a fresh one so the session lock never leaks into
			// the pool pinned to a dead connection.
			uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = conn.Exec(uctx, `SELECT pg_advisory_unlock(hashtext($1))`, key)
			conn.Release()
		})
	}
	return release, true, nil
}
