// Package domainhealth runs the daily domain health checks (ROADMAP
// v0.5): for every verified domain it re-resolves the expected records
// (the same dnscheck the verify path uses) and persists dns_drift +
// dns_checked_at, and for every verified sending domain it queries DNS
// blocklists for the domain and the IPs it resolves to, persisting the
// listed zones as blocklisted + blocklist_checked_at. Each run also
// appends one domain_health_checks snapshot (best-effort: a failed
// history write never fails the check) so operators can see transitions
// over time; a snapshot is written only when at least one of the DNS or
// blocklist checks succeeded, carrying the previous state for the one
// that failed. The alerts evaluator turns drift or a listing into a
// notice; this package only records health, never delivers.
package domainhealth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/Dvorinka/herald/internal/dnscheck"
	"github.com/Dvorinka/herald/internal/store"
)

const defaultInterval = 24 * time.Hour

// defaultLookupTimeout bounds one domain's blocklist pass (domain-zone
// queries plus IP expansion and IP-zone queries).
const defaultLookupTimeout = 10 * time.Second

// Blocklist zones queried daily. The domain zones take the domain name
// itself; the IP zones take each IPv4 the domain resolves to and the
// IPv4s of its MX hosts, reversed. dnsbl.sorbs.net was retired in June 2024
// and Spamhaus's domain blocklist zone is dbl.spamhaus.org.
var (
	domainBlocklistZones = []string{"dbl.spamhaus.org"}
	ipBlocklistZones     = []string{"zen.spamhaus.org"}
)

// DomainBlocklistZones and IPBlocklistZones expose the default zones above so
// other preflight paths (herald doctor direct) query the same lists instead of
// maintaining a second copy.
var (
	DomainBlocklistZones = domainBlocklistZones
	IPBlocklistZones     = ipBlocklistZones
)

// IsDiagnosticBlocklistIP reports whether ip is a DNSBL error/policy return
// code (127.255.255.0/24, used by Spamhaus for open-resolver blocks, query
// limits, and invalid queries) rather than an actual blocklist listing.
func IsDiagnosticBlocklistIP(ip net.IP) bool {
	v4 := ip.To4()
	return v4 != nil && v4[0] == 127 && v4[1] == 255 && v4[2] == 255
}

// maxBlocklistIPs caps the IPs expanded per domain so a domain with many
// A/MX addresses cannot fan out unbounded DNSBL queries.
const maxBlocklistIPs = 16

// BlocklistResolver is the resolver surface the blocklist pass needs; a
// nil func falls back to the system resolver (dnscheck defaults).
// LookupA answers a DNSBL query: any address back means listed, a
// not-found error means clean.
type BlocklistResolver struct {
	LookupIP func(context.Context, string) ([]net.IP, error)
	LookupMX func(context.Context, string) ([]*net.MX, error)
	LookupA  func(context.Context, string) ([]net.IP, error)
}

// Option customizes a Checker.
type Option func(*Checker)

// WithConcurrency bounds how many domains one pass checks at once.
// 1 restores the sequential pass. Default 8: each domain's work is
// independent DNS lookups + its own state/history writes, so a slow
// resolver on one domain no longer serialises the whole daily pass.
func WithConcurrency(n int) Option {
	return func(c *Checker) {
		if n > 0 {
			c.concurrency = n
		}
	}
}

// WithBlocklistZones overrides the default DNSBL domain and IP zones. Passing
// a non-nil empty slice disables lookups for that category completely (for
// sovereign or air-gapped deployments).
func WithBlocklistZones(domainZones, ipZones []string) Option {
	return func(c *Checker) {
		if domainZones != nil {
			c.domainZones = slices.Clone(domainZones)
		}
		if ipZones != nil {
			c.ipZones = slices.Clone(ipZones)
		}
	}
}

// WithMXHost sets the built-in SMTP MX target host checked for receiving domains.
func WithMXHost(host string) Option {
	return func(c *Checker) {
		c.mxHost = dnscheck.NormalizeMXHost(host)
	}
}

type Checker struct {
	store            *store.Store
	log              *slog.Logger
	concurrency      int
	interval         time.Duration
	instanceProvider string
	mxHost           string
	domainZones      []string
	ipZones          []string
	lookupTXT        func(context.Context, string) ([]string, error)
	lookupIP         func(context.Context, string) ([]net.IP, error)
	lookupMX         func(context.Context, string) ([]*net.MX, error)
	lookupA          func(context.Context, string) ([]net.IP, error)
	lookupTimeout    time.Duration
	now              func() time.Time
}

// New builds a checker. A nil lookupTXT or nil BlocklistResolver funcs
// use the system resolver; tests inject fakes so no external network is
// touched.
func New(st *store.Store, log *slog.Logger, instanceProvider string, lookupTXT func(context.Context, string) ([]string, error), br BlocklistResolver, opts ...Option) *Checker {
	if lookupTXT == nil {
		lookupTXT = dnscheck.LookupTXT
	}
	if br.LookupIP == nil {
		br.LookupIP = dnscheck.LookupIP
	}
	if br.LookupMX == nil {
		br.LookupMX = dnscheck.LookupMX
	}
	if br.LookupA == nil {
		br.LookupA = dnscheck.LookupIP
	}
	c := &Checker{
		store:            st,
		log:              log,
		concurrency:      8,
		interval:         defaultInterval,
		instanceProvider: instanceProvider,
		domainZones:      slices.Clone(domainBlocklistZones),
		ipZones:          slices.Clone(ipBlocklistZones),
		lookupTXT:        lookupTXT,
		lookupIP:         br.LookupIP,
		lookupMX:         br.LookupMX,
		lookupA:          br.LookupA,
		lookupTimeout:    defaultLookupTimeout,
		now:              time.Now,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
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
	// One replica per pass: state writes would converge, but each extra
	// pass appends a duplicate domain_health_checks snapshot per domain.
	// The advisory lock is the claim; the loser waits for its next pass.
	release, locked, err := c.store.TryAdvisoryLock(ctx, "herald.domain-health-check")
	if err != nil {
		c.log.ErrorContext(ctx, "domain health check lock", "error", err)
		return
	}
	if !locked {
		c.log.InfoContext(ctx, "domain health check skipped: another replica holds the check lock")
		return
	}
	defer release()
	if err := c.CheckOnce(ctx, c.now()); err != nil {
		c.log.ErrorContext(ctx, "domain health check", "error", err)
	}
}

// CheckOnce runs one pass at `now` over every verified domain. Drift is a
// required record resolving to anything other than its expected value (or
// not resolving at all). A failed lookup persists nothing for that check:
// a resolver outage is not evidence of drift or of a listing, mirroring
// the verify path. The two checks fail independently, and per-domain
// failures never fail the pass for the rest.
func (c *Checker) CheckOnce(ctx context.Context, now time.Time) error {
	domains, err := c.store.ListVerifiedDomains(ctx)
	if err != nil {
		return err
	}
	sem := make(chan struct{}, c.concurrency)
	var wg sync.WaitGroup
	for _, d := range domains {
		wg.Add(1)
		sem <- struct{}{}
		go func(d store.Domain) {
			defer wg.Done()
			defer func() { <-sem }()
			c.checkDomain(ctx, d, now)
		}(d)
	}
	wg.Wait()
	return nil
}

// checkDomain runs the DNS-drift and blocklist checks for one domain and
// appends its history snapshot.
func (c *Checker) checkDomain(ctx context.Context, d store.Domain, now time.Time) {
	{
		found, required, lookupFailed := dnscheck.CheckRequiredWithOptions(ctx, d, dnscheck.Options{InstanceProvider: c.instanceProvider, MXHost: c.mxHost}, c.lookupTXT, c.lookupMX)
		drift := d.DNSDrift
		dnsOK := false
		if lookupFailed {
			c.log.WarnContext(ctx, "domain health lookup failed; keeping previous drift state",
				"domain_id", d.ID, "domain", d.Name)
		} else {
			drift = found < required
			if err := c.store.SetDomainHealth(ctx, d.ID, drift, now); err != nil {
				c.log.ErrorContext(ctx, "domain health check", "domain_id", d.ID, "domain", d.Name, "error", err)
			} else {
				dnsOK = true
				if drift != d.DNSDrift {
					c.log.InfoContext(ctx, "domain DNS drift changed", "domain_id", d.ID, "domain", d.Name, "dns_drift", drift)
				}
			}
		}
		blocklisted := d.Blocklisted
		blocklistOK := false
		if d.Sending {
			if zones, ok := c.checkBlocklist(ctx, d, now); ok {
				blocklisted = zones
				blocklistOK = true
			}
		}
		if dnsOK || blocklistOK {
			snap := store.DomainHealthCheck{
				ProjectID: d.ProjectID, DomainID: d.ID, CheckedAt: now,
				DNSDrift: drift, RecordsRequired: required, Blocklisted: blocklisted,
			}
			if dnsOK {
				snap.RecordsFound = &found
			}
			if _, err := c.store.RecordDomainHealthCheck(ctx, snap); err != nil {
				c.log.ErrorContext(ctx, "domain health history", "domain_id", d.ID, "domain", d.Name, "error", err)
			}
		}
	}
}

// checkBlocklist runs one domain's DNSBL pass and persists its result. A
// failed lookup keeps the previous listing and checked_at untouched and
// reports ok=false so the caller carries that previous state into the
// run's history snapshot.
func (c *Checker) checkBlocklist(ctx context.Context, d store.Domain, now time.Time) (zones []string, ok bool) {
	bctx, cancel := context.WithTimeout(ctx, c.lookupTimeout)
	defer cancel()
	zones, failed := c.listedZones(bctx, d.Name)
	if failed {
		c.log.WarnContext(ctx, "domain blocklist lookup failed; keeping previous blocklist state",
			"domain_id", d.ID, "domain", d.Name)
		return nil, false
	}
	if err := c.store.SetDomainBlocklist(ctx, d.ID, zones, now); err != nil {
		c.log.ErrorContext(ctx, "domain blocklist check", "domain_id", d.ID, "domain", d.Name, "error", err)
		return nil, false
	}
	if !slices.Equal(zones, d.Blocklisted) {
		c.log.InfoContext(ctx, "domain blocklist state changed", "domain_id", d.ID, "domain", d.Name, "blocklisted", zones)
	}
	return zones, true
}

// listedZones returns the zones the domain is listed on. failed reports a
// non-not-found lookup error anywhere in the pass, in which case the
// caller must keep the previous state rather than record a partial
// answer (a SERVFAIL is not evidence of a clean domain).
func (c *Checker) listedZones(ctx context.Context, name string) ([]string, bool) {
	zones := []string{}
	seen := map[string]bool{}
	list := func(zone string) {
		if !seen[zone] {
			seen[zone] = true
			zones = append(zones, zone)
		}
	}
	if len(c.domainZones) == 0 && len(c.ipZones) == 0 {
		return zones, false
	}
	for _, zone := range c.domainZones {
		listed, failed := c.queryListed(ctx, name+"."+zone)
		if failed {
			return nil, true
		}
		if listed {
			list(zone)
		}
	}
	if len(c.ipZones) == 0 {
		return zones, false
	}
	ips, failed := c.resolveIPs(ctx, name)
	if failed {
		return nil, true
	}
	for _, ip := range ips {
		for _, zone := range c.ipZones {
			listed, failed := c.queryListed(ctx, reverseIPv4(ip)+"."+zone)
			if failed {
				return nil, true
			}
			if listed {
				list(zone)
			}
		}
	}
	return zones, false
}

// queryListed reports whether a DNSBL query host is listed: a non-diagnostic
// 127.x A answer is a listing, 127.255.255.x diagnostic/policy error codes
// fail the lookup so open resolvers never trigger false positives, a
// not-found answer is clean, and any other error fails the query.
func (c *Checker) queryListed(ctx context.Context, host string) (listed, failed bool) {
	addrs, err := c.lookupA(ctx, host)
	if err != nil {
		if isNotFound(err) {
			return false, false
		}
		return false, true
	}
	if len(addrs) == 0 {
		return false, false
	}
	sawDiagnostic := false
	for _, a := range addrs {
		if IsDiagnosticBlocklistIP(a) {
			sawDiagnostic = true
			continue
		}
		v4 := a.To4()
		if v4 != nil && v4[0] == 127 {
			return true, false
		}
	}
	if sawDiagnostic {
		return false, true
	}
	return false, false
}

// resolveIPs expands a domain to the IPv4 addresses the IP zones are
// queried for: the domain's own A records, then its MX hosts' addresses
// in MX preference order. A not-found answer contributes no addresses; a
// genuine lookup failure fails the expansion. IPv6 addresses are skipped
// (the configured IP zones answer IPv4 queries here).
func (c *Checker) resolveIPs(ctx context.Context, name string) ([]net.IP, bool) {
	ips := []net.IP{}
	seen := map[string]bool{}
	add := func(list []net.IP) {
		for _, ip := range list {
			ip4 := ip.To4()
			if ip4 == nil {
				continue
			}
			key := ip4.String()
			if seen[key] || len(ips) >= maxBlocklistIPs {
				continue
			}
			seen[key] = true
			ips = append(ips, ip4)
		}
	}
	own, err := c.lookupIP(ctx, name)
	switch {
	case err == nil:
		add(own)
	case !isNotFound(err):
		return nil, true
	}
	mxs, err := c.lookupMX(ctx, name)
	switch {
	case err == nil:
		slices.SortFunc(mxs, func(a, b *net.MX) int {
			switch {
			case a.Pref < b.Pref:
				return -1
			case a.Pref > b.Pref:
				return 1
			}
			return 0
		})
		for _, mx := range mxs {
			hostIPs, err := c.lookupIP(ctx, trimDot(mx.Host))
			switch {
			case err == nil:
				add(hostIPs)
			case !isNotFound(err):
				return nil, true
			}
		}
	case !isNotFound(err):
		return nil, true
	}
	return ips, false
}

func isNotFound(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) && dnsErr.IsNotFound
}

func trimDot(host string) string {
	for len(host) > 0 && host[len(host)-1] == '.' {
		host = host[:len(host)-1]
	}
	return host
}

// reverseIPv4 renders an IPv4 address octet-reversed for a DNSBL query
// (192.0.2.1 becomes 1.2.0.192).
func reverseIPv4(ip net.IP) string {
	ip4 := ip.To4()
	if ip4 == nil {
		return ""
	}
	return fmt.Sprintf("%d.%d.%d.%d", ip4[3], ip4[2], ip4[1], ip4[0])
}
