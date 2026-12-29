// Package retention runs the nightly body sweeper (ROADMAP §4.8).
package retention

import (
	"context"
	"log/slog"
	"time"

	"github.com/Dvorinka/herald/internal/store"
)

type Sweeper struct {
	store    *store.Store
	log      *slog.Logger
	interval time.Duration
}

func New(st *store.Store, log *slog.Logger) *Sweeper {
	return &Sweeper{store: st, log: log, interval: 24 * time.Hour}
}

// Run sweeps once at startup (catching up after downtime), then nightly.
func (s *Sweeper) Run(ctx context.Context) {
	s.once(ctx)
	t := time.NewTicker(s.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.once(ctx)
		}
	}
}

func (s *Sweeper) once(ctx context.Context) {
	// Bound one sweep so a lock wait or stalled query can never keep the
	// cluster-wide advisory lock held indefinitely.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	// One replica per pass: the sweep and the rollup recompute are
	// idempotent, but running them on every replica is wasted work (and
	// lock contention on the rollup window). The advisory lock is the
	// claim: the loser of the race simply waits for its next pass.
	release, locked, err := s.store.TryAdvisoryLock(ctx, "herald.retention-sweep")
	if err != nil {
		s.log.ErrorContext(ctx, "retention sweep lock", "error", err)
		return
	}
	if !locked {
		s.log.InfoContext(ctx, "retention sweep skipped: another replica holds the sweep lock")
		return
	}
	defer release()
	// Refresh the materialized daily event rollups alongside the sweep
	// (same nightly cadence; the window recompute includes today).
	if err := s.store.EnsureEventPartitions(ctx, time.Now()); err != nil {
		s.log.ErrorContext(ctx, "ensure events partitions", "error", err)
	}
	if err := s.store.RefreshEventRollups(ctx, time.Now()); err != nil {
		s.log.ErrorContext(ctx, "refresh event rollups", "error", err)
	}
	res, err := s.store.SweepRetentionOnce(ctx)
	if err != nil {
		s.log.ErrorContext(ctx, "retention sweep", "error", err)
		return
	}
	if res.InboundNulled > 0 || res.OutboundNulled > 0 || res.HealthChecksDeleted > 0 || res.ExpiredAddressesDeleted > 0 {
		s.log.InfoContext(ctx, "retention sweep", "inbound_nulled", res.InboundNulled, "outbound_nulled", res.OutboundNulled, "health_checks_deleted", res.HealthChecksDeleted, "expired_addresses_deleted", res.ExpiredAddressesDeleted)
	}
}
