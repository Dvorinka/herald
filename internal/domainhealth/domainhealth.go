// Package domainhealth runs the daily DNS drift check (ROADMAP v0.5): for
// every verified domain it re-resolves the expected records (the same
// dnscheck the verify path uses) and persists dns_drift + dns_checked_at.
// The alerts evaluator turns a drifting project into a dns_drift notice;
// this package only records health, never delivers.
package domainhealth

import (
	"context"
	"log/slog"
	"time"

	"github.com/Dvorinka/herald/internal/dnscheck"
	"github.com/Dvorinka/herald/internal/store"
)

const defaultInterval = 24 * time.Hour

type Checker struct {
	store            *store.Store
	log              *slog.Logger
	interval         time.Duration
	instanceProvider string
	lookupTXT        func(context.Context, string) ([]string, error)
	now              func() time.Time
}

// New builds a checker. A nil lookupTXT uses the system resolver; tests
// inject a fake so no external network is touched.
func New(st *store.Store, log *slog.Logger, instanceProvider string, lookupTXT func(context.Context, string) ([]string, error)) *Checker {
	if lookupTXT == nil {
		lookupTXT = dnscheck.LookupTXT
	}
	return &Checker{
		store:            st,
		log:              log,
		interval:         defaultInterval,
		instanceProvider: instanceProvider,
		lookupTXT:        lookupTXT,
		now:              time.Now,
	}
}

// Run checks once at startup (catching up after downtime), then daily,
// until the context ends.
func (c *Checker) Run(ctx context.Context) {
	c.once(ctx)
	t := time.NewTicker(c.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.once(ctx)
		}
	}
}

func (c *Checker) once(ctx context.Context) {
	if err := c.CheckOnce(ctx, c.now()); err != nil {
		c.log.ErrorContext(ctx, "domain health check", "error", err)
	}
}

// CheckOnce runs one pass at `now` over every verified domain. Drift is a
// required record resolving to anything other than its expected value (or
// not resolving at all). A failed lookup persists nothing for that domain:
// a resolver outage is not evidence of drift, mirroring the verify path.
// Per-domain failures are logged and never fail the pass for the rest.
func (c *Checker) CheckOnce(ctx context.Context, now time.Time) error {
	domains, err := c.store.ListVerifiedDomains(ctx)
	if err != nil {
		return err
	}
	for _, d := range domains {
		found, required, lookupFailed := dnscheck.CheckRequired(ctx, d, c.instanceProvider, c.lookupTXT)
		if lookupFailed {
			c.log.WarnContext(ctx, "domain health lookup failed; keeping previous drift state",
				"domain_id", d.ID, "domain", d.Name)
			continue
		}
		drift := found < required
		if err := c.store.SetDomainHealth(ctx, d.ID, drift, now); err != nil {
			c.log.ErrorContext(ctx, "domain health check", "domain_id", d.ID, "domain", d.Name, "error", err)
			continue
		}
		if drift != d.DNSDrift {
			c.log.InfoContext(ctx, "domain DNS drift changed", "domain_id", d.ID, "domain", d.Name, "dns_drift", drift)
		}
	}
	return nil
}
