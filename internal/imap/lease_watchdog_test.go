package imap

import (
	"context"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"
)

// The lease watchdog must cancel the session at acquiredAt+TTL even
// when a renewal RPC is blocked past its context deadline, and the
// time between AcquireIMAPLease and startRenewal (the post-acquisition
// re-read in acquireLease) must count against that TTL: a lease whose
// confirmation instant has already passed by the time startRenewal
// runs is declared lost immediately, without a renewal attempt.
func TestStartRenewalWatchdogCancelsWhileRenewBlocked(t *testing.T) {
	const ttl = 900 * time.Millisecond

	t.Run("blocking renew is abandoned at acquiredAt+TTL", func(t *testing.T) {
		// 250ms of the TTL was consumed between acquiring the lease
		// and starting renewal, as a slow post-acquisition DB
		// re-read would cause.
		acquiredAt := time.Now().Add(-250 * time.Millisecond)
		confirmedUntil := acquiredAt.Add(ttl)

		entered := make(chan struct{}, 1)
		deadlineCh := make(chan time.Time, 1)
		release := make(chan struct{})
		returned := make(chan struct{})
		p := New(nil, testKey(), slog.New(slog.NewTextHandler(io.Discard, nil)))
		p.OwnerID = "replica-1"
		p.LeaseTTL = ttl
		p.RenewLeaseFunc = func(ctx context.Context, sourceID, owner string, leaseGen int64, leaseTTL time.Duration) (bool, error) {
			if deadline, ok := ctx.Deadline(); ok {
				select {
				case deadlineCh <- deadline:
				default:
				}
			}
			select {
			case entered <- struct{}{}:
			default:
			}
			// Block well past the TTL, ignoring context
			// cancellation entirely (a stuck driver call).
			<-release
			close(returned)
			return true, nil
		}

		sessCtx, cancel, lost := p.startRenewal(context.Background(), "src_watchdog", sourceLease{gen: 7, held: true, acquiredAt: acquiredAt})
		defer cancel()
		defer func() {
			select {
			case <-release:
			default:
				close(release)
			}
			select {
			case <-returned:
			case <-time.After(2 * time.Second):
			}
		}()

		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("renewal never started")
		}
		// The renewal context must be capped at confirmedUntil, not
		// merely at now+TTL/2.
		select {
		case deadline := <-deadlineCh:
			if deadline.After(confirmedUntil.Add(20 * time.Millisecond)) {
				t.Fatalf("renew deadline %v is past confirmedUntil %v", deadline, confirmedUntil)
			}
		default:
			t.Fatal("renewal context carried no deadline")
		}

		select {
		case <-sessCtx.Done():
		case <-time.After(3 * time.Second):
			t.Fatal("sessCtx never cancelled while renewal was blocked")
		}
		cancelledAt := time.Now()
		if cancelledAt.After(confirmedUntil.Add(300 * time.Millisecond)) {
			t.Fatalf("sessCtx cancelled at %v, want at or before acquiredAt+TTL %v (plus scheduling slack)", cancelledAt, confirmedUntil)
		}
		if !lost.Load() {
			t.Fatal("lost is false after the watchdog fired")
		}
		// The renewal RPC is still blocked: cancellation came from
		// the decoupled watchdog, not from the RPC returning.
		select {
		case <-returned:
			t.Fatal("renewal returned before sessCtx cancelled; watchdog did not act independently")
		default:
		}
	})

	t.Run("already expired after delayed read", func(t *testing.T) {
		var renewCalls atomic.Int32
		p := New(nil, testKey(), slog.New(slog.NewTextHandler(io.Discard, nil)))
		p.OwnerID = "replica-1"
		p.LeaseTTL = ttl
		p.RenewLeaseFunc = func(context.Context, string, string, int64, time.Duration) (bool, error) {
			renewCalls.Add(1)
			return true, nil
		}
		acquiredAt := time.Now().Add(-2 * ttl)
		sessCtx, cancel, lost := p.startRenewal(context.Background(), "src_watchdog", sourceLease{gen: 7, held: true, acquiredAt: acquiredAt})
		defer cancel()
		if sessCtx.Err() == nil {
			t.Fatal("sessCtx is live for a lease that expired during the post-acquisition read")
		}
		if !lost.Load() {
			t.Fatal("lost is false for an already-expired lease")
		}
		time.Sleep(150 * time.Millisecond)
		if got := renewCalls.Load(); got != 0 {
			t.Fatalf("renewals attempted = %d, want 0 for an already-expired lease", got)
		}
	})
}
