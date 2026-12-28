package imap

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Dvorinka/herald/internal/egress"
	"github.com/Dvorinka/herald/internal/inbound"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

// Poll cadence and batch size. Each pass ingests at most
// DefaultMaxPerPoll messages per source, oldest unseen first. Sources
// whose server advertises IDLE additionally get a watcher connection
// (one held-open connection per source, see watchSource) that wakes on
// server notification; the interval poll stays the backstop for
// everything else.
const (
	DefaultInterval   = time.Minute
	DefaultMaxPerPoll = 50
	// DefaultMaxConcurrentSources bounds how many mailboxes one
	// PollOnce pass polls at once. Each poll is an independent dial +
	// ingest, so a slow mailbox no longer serialises the whole pass;
	// the bound keeps a large fleet from fanning out unbounded dials.
	DefaultMaxConcurrentSources = 4
)

// Poller polls every enabled imap source on an interval. Failures are
// per-source and per-message: one bad mailbox (or bad credentials)
// logs and is skipped, and a message whose store failed is left
// unseen so the next poll retries it. The poller never logs mailbox
// passwords, OAuth tokens or message bodies.
type Poller struct {
	Store   *store.Store
	Secret  secret.Key
	Keyring *secret.Keyring
	Log     *slog.Logger

	Interval               time.Duration // 0: DefaultInterval
	MaxPerPoll             int           // 0: DefaultMaxPerPoll
	MaxConcurrentSources   int           // 0: DefaultMaxConcurrentSources; 1 restores the sequential pass
	MaxMessageBytes        int64         // 0: client's default (40 MiB)
	AllowLoopbackPlaintext bool          // dev/test loopback hosts only; see Config
	DisableIDLE            bool          // true: polling only, no IDLE watchers

	// HTTPClient carries OAuth2 token exchanges. Nil: a netguard-guarded
	// client (the operator's private allowlist does not apply — token
	// endpoints are fixed provider hosts). Tests inject the httptest
	// server's client.
	HTTPClient *http.Client
	// OAuthTokenURL overrides the provider token endpoint for every
	// provider. Test seam only (httptest); production leaves it empty.
	OAuthTokenURL string

	// TLSConfig and DialFunc are test seams. Production leaves both
	// nil: TLS with system roots via Dial.
	TLSConfig *tls.Config
	DialFunc  func(ctx context.Context, cfg Config) (Session, error)

	// OwnerID identifies this replica's lease ownership. Empty:
	// generated per Poller (hostname + random).
	OwnerID string
	// LeaseTTL is how long an IMAP source lease is held before
	// renewal. 0: 90s.
	LeaseTTL time.Duration
	// RenewLeaseFunc renews the lease. Nil: Store.RenewIMAPLease.
	// Test seam: a renewal that blocks past its context deadline
	// (a stuck DB call) must not delay the lease watchdog.
	RenewLeaseFunc func(ctx context.Context, sourceID, owner string, leaseGen int64, ttl time.Duration) (bool, error)
	// Guard validates IMAP dial targets (nil: default guard).
	// DisableGuard is the test seam for loopback servers.
	Guard        *netguard.Guard
	DisableGuard bool
	// DisableLease skips Postgres lease acquisition (tests that
	// exercise poll logic without lease columns). Production never
	// sets it: without the lease two replicas double-poll.
	DisableLease bool

	mu     sync.Mutex
	active map[string]bool
	owner  string
}

func New(st *store.Store, key secret.Key, log *slog.Logger) *Poller {
	return &Poller{Store: st, Secret: key, Log: log, active: map[string]bool{}}
}

const defaultLeaseTTL = 90 * time.Second

func (p *Poller) leaseTTL() time.Duration {
	if p.LeaseTTL > 0 {
		return p.LeaseTTL
	}
	return defaultLeaseTTL
}

func (p *Poller) ownerID() string {
	if p.OwnerID != "" {
		return p.OwnerID
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.owner == "" {
		host, _ := os.Hostname()
		var b [8]byte
		_, _ = rand.Read(b[:])
		p.owner = host + "-" + hex.EncodeToString(b[:])
	}
	return p.owner
}

// claimLocal marks a source as managed by this Poller in-process.
// ONE owner loop manages each source: a watcher and a poll pass on
// the same replica must never hold sessions on the same mailbox.
func (p *Poller) claimLocal(sourceID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active == nil {
		p.active = map[string]bool{}
	}
	if p.active[sourceID] {
		return false
	}
	p.active[sourceID] = true
	return true
}

func (p *Poller) releaseLocal(sourceID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.active, sourceID)
}

type sourceLease struct {
	gen         int64
	credVersion int64
	held        bool
	// acquiredAt is when acquisition started (recorded before the
	// AcquireIMAPLease RPC, so the post-acquisition re-read counts
	// against the TTL): the lease is unconfirmed past
	// acquiredAt+TTL until a renewal succeeds.
	acquiredAt time.Time
}

// acquireLease claims the Postgres lease for src and re-reads the row
// so credentials are fresh post-acquisition. Returns the fresh row.
func (p *Poller) acquireLease(ctx context.Context, src store.InboundSource) (store.InboundSource, sourceLease, bool) {
	if p.DisableLease {
		return src, sourceLease{}, true
	}
	acquiredAt := time.Now()
	gen, ok, err := p.Store.AcquireIMAPLease(ctx, src.ID, p.ownerID(), p.leaseTTL())
	if err != nil {
		p.log().WarnContext(ctx, "imap lease: acquire", "source", src.ID, "error", err)
		return src, sourceLease{}, false
	}
	if !ok {
		return src, sourceLease{}, false
	}
	fresh, err := p.Store.GetInboundSource(ctx, src.ProjectID, src.ID)
	if err != nil {
		_ = p.Store.ReleaseIMAPLease(ctx, src.ID, p.ownerID(), gen)
		p.log().WarnContext(ctx, "imap lease: re-read source", "source", src.ID, "error", err)
		return src, sourceLease{}, false
	}
	fresh.LeaseGen = gen
	return fresh, sourceLease{gen: gen, credVersion: fresh.CredVersion, held: true, acquiredAt: acquiredAt}, true
}

// renewIMAPLease is the renewal RPC behind RenewLeaseFunc (test
// seam) or the store.
func (p *Poller) renewIMAPLease(ctx context.Context, sourceID string, leaseGen int64) (bool, error) {
	if p.RenewLeaseFunc != nil {
		return p.RenewLeaseFunc(ctx, sourceID, p.ownerID(), leaseGen, p.leaseTTL())
	}
	return p.Store.RenewIMAPLease(ctx, sourceID, p.ownerID(), leaseGen, p.leaseTTL())
}

// startRenewal renews the lease on a ticker tied to ctx; on loss it
// cancels the returned context, which tears the session down. The
// lease is only "confirmed" until confirmedUntil (seeded at
// acquiredAt+TTL, then the last successful renewal start + TTL): if
// that instant passes — repeated DB errors, a hung renewal — the
// lease is declared lost just as it would be if renewal reported a
// takeover, so a deaf replica steps down instead of polling on an
// unconfirmed lease forever.
//
// The expiry watchdog is decoupled from the renewal RPC loop: an
// AfterFunc timer guarded by mu fires at confirmedUntil and cancels
// the session even while a RenewIMAPLease call is blocked (a context
// deadline alone cannot be trusted to unwind a stuck driver call).
// Renewal ticks cap their context at min(now+TTL/2, confirmedUntil)
// so a well-behaved RPC also stops waiting at the expiry instant.
func (p *Poller) startRenewal(ctx context.Context, sourceID string, lease sourceLease) (context.Context, context.CancelFunc, *atomic.Bool) {
	lost := &atomic.Bool{}
	if p.DisableLease || !lease.held {
		return ctx, func() {}, lost
	}
	child, cancel := context.WithCancel(ctx)
	confirmedUntil := lease.acquiredAt.Add(p.leaseTTL())
	if lease.acquiredAt.IsZero() {
		confirmedUntil = time.Now().Add(p.leaseTTL())
	}
	if time.Now().After(confirmedUntil) {
		lost.Store(true)
		p.log().WarnContext(child, "imap lease: already expired after acquisition; closing session", "source", sourceID)
		cancel()
		return child, cancel, lost
	}
	interval := p.leaseTTL() / 3
	if interval < 50*time.Millisecond {
		interval = 50 * time.Millisecond
	}
	var mu sync.Mutex
	var timer *time.Timer
	timer = time.AfterFunc(time.Until(confirmedUntil), func() {
		mu.Lock()
		until := confirmedUntil
		if time.Now().Before(until) {
			// Stale firing racing a renewal reset: re-arm for
			// the still-current confirmation instant.
			timer.Reset(time.Until(until))
			mu.Unlock()
			return
		}
		mu.Unlock()
		lost.Store(true)
		p.log().WarnContext(context.WithoutCancel(child), "imap lease: renewal unconfirmed past lease expiry; closing session", "source", sourceID)
		cancel()
	})
	go func() {
		<-child.Done()
		mu.Lock()
		timer.Stop()
		mu.Unlock()
	}()
	go func() {
		defer func() {
			mu.Lock()
			timer.Stop()
			mu.Unlock()
		}()
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-child.Done():
				return
			case <-t.C:
				now := time.Now()
				mu.Lock()
				until := confirmedUntil
				mu.Unlock()
				if !now.Before(until) {
					continue
				}
				capDeadline := now.Add(p.leaseTTL() / 2)
				if until.Before(capDeadline) {
					capDeadline = until
				}
				renewCtx, renewCancel := context.WithDeadline(child, capDeadline)
				renewStart := time.Now()
				ok, err := p.renewIMAPLease(renewCtx, sourceID, lease.gen)
				renewCancel()
				if err != nil {
					if child.Err() != nil {
						return
					}
					// Not confirmed: the watchdog timer
					// decides. Keep retrying on the ticker
					// until it fires.
					p.log().WarnContext(child, "imap lease: renew", "source", sourceID, "error", err)
					continue
				}
				if !ok {
					lost.Store(true)
					p.log().WarnContext(child, "imap lease: lost; closing session", "source", sourceID)
					cancel()
					return
				}
				if lost.Load() || child.Err() != nil {
					return
				}
				mu.Lock()
				if !lost.Load() && child.Err() == nil {
					confirmedUntil = renewStart.Add(p.leaseTTL())
					timer.Stop()
					timer.Reset(time.Until(confirmedUntil))
				}
				mu.Unlock()
				if child.Err() != nil {
					return
				}
			}
		}
	}()
	return child, cancel, lost
}

func (p *Poller) releaseLease(ctx context.Context, sourceID string, lease sourceLease) {
	if p.DisableLease || !lease.held {
		return
	}
	// Release with a background context: ctx may already be cancelled
	// (shutdown / lease-loss teardown), and a leaked lease would block
	// the next owner until TTL expiry.
	if err := p.Store.ReleaseIMAPLease(context.Background(), sourceID, p.ownerID(), lease.gen); err != nil {
		p.log().WarnContext(ctx, "imap lease: release", "source", sourceID, "error", err)
	}
}

func (p *Poller) log() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.Default()
}

func (p *Poller) interval() time.Duration {
	if p.Interval > 0 {
		return p.Interval
	}
	return DefaultInterval
}

func (p *Poller) maxPerPoll() int {
	if p.MaxPerPoll > 0 {
		return p.MaxPerPoll
	}
	return DefaultMaxPerPoll
}

func (p *Poller) maxConcurrentSources() int {
	if p.MaxConcurrentSources > 0 {
		return p.MaxConcurrentSources
	}
	return DefaultMaxConcurrentSources
}

func (p *Poller) dial(ctx context.Context, cfg Config) (Session, error) {
	if p.DialFunc != nil {
		return p.DialFunc(ctx, cfg)
	}
	return Dial(ctx, cfg)
}

func (p *Poller) httpClient() *http.Client {
	if p.HTTPClient != nil {
		return p.HTTPClient
	}
	return netguard.NewDefault().HTTPClient(30 * time.Second)
}

func (p *Poller) exchange(ctx context.Context, provider OAuthProvider, creds store.InboundSourceCredentials) (TokenResult, error) {
	endpoint := p.OAuthTokenURL
	if endpoint == "" {
		endpoint = provider.TokenURL()
	}
	return ExchangeRefreshToken(ctx, p.httpClient(), endpoint, provider, creds.OAuthClientID, creds.OAuthClientSecret, creds.OAuthRefreshToken)
}

// Run polls once at startup (catching up after downtime), starts an
// IDLE watcher per enabled source, then re-polls on the interval like
// the retention sweeper. The interval poll is the backstop: it covers
// sources without IDLE, watchers that ended, and tokens refreshed
// between watcher reconnects.
func (p *Poller) Run(ctx context.Context) {
	p.PollOnce(ctx)
	watchers := map[string]context.CancelFunc{}
	defer func() {
		for _, cancel := range watchers {
			cancel()
		}
	}()
	p.reconcileWatchers(ctx, watchers)
	t := time.NewTicker(p.interval())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p.PollOnce(ctx)
			p.reconcileWatchers(ctx, watchers)
		}
	}
}

// reconcileWatchers starts a watcher for every enabled source that
// lacks one and cancels watchers for sources that disappeared or were
// disabled. Called only from Run's goroutine.
func (p *Poller) reconcileWatchers(ctx context.Context, watchers map[string]context.CancelFunc) {
	if p.DisableIDLE {
		return
	}
	sources, err := p.Store.ListEnabledInboundSourcesByType(ctx, store.InboundSourceIMAP)
	if err != nil {
		p.log().WarnContext(ctx, "imap idle: list sources for watchers", "error", err)
		return
	}
	live := map[string]bool{}
	for _, src := range sources {
		live[src.ID] = true
		if _, ok := watchers[src.ID]; ok {
			continue
		}
		child, cancel := context.WithCancel(ctx)
		watchers[src.ID] = cancel
		src := src
		go p.watchSource(child, src)
	}
	for id, cancel := range watchers {
		if !live[id] {
			cancel()
			delete(watchers, id)
		}
	}
}

// watchSource holds one connection per source: ingest, then IDLE-wait
// up to the poll interval, ingest again on wakeup (or on timeout, the
// same backstop poll PollOnce would do, just on this connection). It
// ends when the server does not advertise IDLE (PollOnce covers the
// source), when IDLE itself fails repeatedly, or when ctx is done.
// On reconnect it re-reads the source row, so a rotated OAuth2 refresh
// token persisted by another pass is picked up.
// Connection choice (MVP): IDLE keeps this one connection open between
// ingests instead of the dial-per-poll churn PollOnce does; a source
// therefore holds at most two connections at once (watcher + backstop).
func (p *Poller) watchSource(ctx context.Context, src store.InboundSource) {
	ctx = egress.WithScope(ctx, src.ProjectID)
	log := p.log()
	if !p.claimLocal(src.ID) {
		return
	}
	defer p.releaseLocal(src.ID)
	src, lease, ok := p.acquireLease(ctx, src)
	if !ok {
		return
	}
	defer p.releaseLease(ctx, src.ID, lease)
	// One renewal loop for the watcher's whole life, across reconnect
	// backoff: stopping it between connects left a window where a
	// takeover during backoff went unnoticed and the next iteration
	// performed a fresh OAuth exchange on a lease it no longer held.
	sessCtx, stopRenewal, lost := p.startRenewal(ctx, src.ID, lease)
	defer stopRenewal()
	for ctx.Err() == nil {
		if sessCtx.Err() != nil || lost.Load() {
			return
		}
		// Re-read credentials on every (re)connect under the lease.
		if fresh, err := p.Store.GetInboundSource(ctx, src.ProjectID, src.ID); err == nil {
			if lease.held && fresh.LeaseGen != lease.gen {
				// Taken over (or released and re-acquired) while we
				// were disconnected: step down before any OAuth
				// exchange or dial on this source.
				log.InfoContext(ctx, "imap idle: lease generation changed; watcher stepping down", "source", src.ID)
				return
			}
			src = fresh
			if lease.held {
				lease.credVersion = fresh.CredVersion
			}
		} else if ctx.Err() == nil {
			log.WarnContext(ctx, "imap idle: re-read source before connect", "source", src.ID, "error", err)
		}
		if sessCtx.Err() != nil || lost.Load() {
			return
		}
		session, username, pol, opened := p.openSource(sessCtx, src, &Stats{}, &lease)
		if !opened {
			if lost.Load() || sessCtx.Err() != nil || ctx.Err() != nil {
				return
			}
			// Transient open failure (bad creds/server down): the
			// interval poll will retry; ending the watcher mirrors
			// the pre-lease behaviour for a source that cannot open.
			return
		}
		if !session.SupportsIDLE() {
			session.Close()
			return
		}
		var stats Stats
		idleErr := error(nil)
		for sessCtx.Err() == nil {
			p.ingest(sessCtx, src, session, username, pol, &stats)
			if sessCtx.Err() != nil {
				break
			}
			_, idleErr = session.Idle(sessCtx, p.interval())
			if idleErr != nil {
				break
			}
			// Woke or timed out: loop ingests again immediately.
		}
		session.Close()
		if lost.Load() {
			log.InfoContext(ctx, "imap idle: lease lost; watcher stepping down", "source", src.ID)
			return
		}
		if ctx.Err() != nil || sessCtx.Err() != nil {
			return
		}
		if idleErr != nil {
			log.WarnContext(ctx, "imap idle: wait failed; reconnecting after the poll interval", "source", src.ID, "error", idleErr)
			// Back off on the lease context, not the bare watcher
			// ctx: a takeover during the wait cancels sessCtx and is
			// caught here (and again at the loop top) before any
			// reconnect work happens.
			select {
			case <-sessCtx.Done():
				return
			case <-time.After(p.interval()):
			}
		}
	}
}

// Stats summarises one PollOnce pass.
type Stats struct {
	Sources    int
	Ingested   int // stored new rows
	Duplicates int // already stored (flagged anyway: the ack had not landed)
	Failed     int // per-message store/fetch failures left unseen
	Skipped    int // sources skipped (bad config/credentials)
}

// PollOnce polls every enabled imap source across projects, up to
// MaxConcurrentSources at a time. It returns an error only when the
// source list itself cannot be read. Per-source work accumulates into
// a local Stats (no shared mutation across goroutines); the pass
// totals are summed after every launched poll finishes.
func (p *Poller) PollOnce(ctx context.Context) (Stats, error) {
	var stats Stats
	sources, err := p.Store.ListEnabledInboundSourcesByType(ctx, store.InboundSourceIMAP)
	if err != nil {
		p.log().ErrorContext(ctx, "imap poll: list sources", "error", err)
		return stats, err
	}
	stats.Sources = len(sources)
	results := make([]Stats, len(sources))
	sem := make(chan struct{}, p.maxConcurrentSources())
	var wg sync.WaitGroup
launched:
	for i, src := range sources {
		select {
		case <-ctx.Done():
			break launched
		case sem <- struct{}{}:
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			results[i] = p.pollSource(ctx, src)
		}()
	}
	wg.Wait()
	for _, r := range results {
		stats.Ingested += r.Ingested
		stats.Duplicates += r.Duplicates
		stats.Failed += r.Failed
		stats.Skipped += r.Skipped
	}
	if stats.Ingested > 0 || stats.Duplicates > 0 || stats.Failed > 0 {
		p.log().InfoContext(ctx, "imap poll", "sources", stats.Sources,
			"ingested", stats.Ingested, "duplicates", stats.Duplicates,
			"failed", stats.Failed, "skipped_sources", stats.Skipped)
	}
	return stats, nil
}

func (p *Poller) pollSource(ctx context.Context, src store.InboundSource) Stats {
	ctx = egress.WithScope(ctx, src.ProjectID)
	var stats Stats
	// One owner per source: if this replica's watcher (or another
	// in-flight poll) already manages it, skip — the lease check
	// below covers other replicas.
	if !p.claimLocal(src.ID) {
		stats.Skipped++
		return stats
	}
	defer p.releaseLocal(src.ID)
	src, lease, ok := p.acquireLease(ctx, src)
	if !ok {
		stats.Skipped++
		return stats
	}
	defer p.releaseLease(ctx, src.ID, lease)
	sessCtx, stopRenewal, lost := p.startRenewal(ctx, src.ID, lease)
	defer stopRenewal()
	session, username, pol, opened := p.openSource(sessCtx, src, &stats, &lease)
	if !opened {
		return stats
	}
	defer session.Close()
	p.ingest(sessCtx, src, session, username, pol, &stats)
	_ = lost
	return stats
}

// ackPolicy is the post-store acknowledgement for a source: delete
// after store wins over move-to-folder, which wins over flagging
// \Seen. Every variant runs only after the message commits.
type ackPolicy struct {
	moveTo      string
	deleteAfter bool
}

func (pol ackPolicy) acknowledge(ctx context.Context, session Session, uid uint32) error {
	switch {
	case pol.deleteAfter:
		return session.Delete(ctx, uid)
	case pol.moveTo != "":
		return session.Move(ctx, uid, pol.moveTo)
	default:
		return session.MarkSeen(ctx, uid)
	}
}

// openSource resolves one source's sign-in and dials it. With an OAuth2
// refresh token stored it exchanges the token first (XOAUTH2) and
// persists a rotated refresh token best-effort; without one it signs
// in with the stored mailbox password. A skip is logged and counted.
func (p *Poller) openSource(ctx context.Context, src store.InboundSource, stats *Stats, lease *sourceLease) (Session, string, ackPolicy, bool) {
	log := p.log()
	skip := func(msg string, err error) {
		stats.Skipped++
		attrs := []any{"source", src.ID, "project", src.ProjectID}
		if err != nil {
			attrs = append(attrs, "error", err)
		}
		log.WarnContext(ctx, "imap source skipped: "+msg, attrs...)
	}

	host := deref(src.Host)
	username := deref(src.Username)
	if host == "" || username == "" {
		skip("host and username are required", nil)
		return nil, "", ackPolicy{}, false
	}
	plain, err := secret.OpenWith(p.Keyring, p.Secret, src.CredentialsEncrypted)
	if err != nil {
		skip("stored credentials cannot be decrypted with this instance key", err)
		return nil, "", ackPolicy{}, false
	}
	creds, err := store.UnmarshalInboundSourceCredentials(plain)
	if err != nil {
		skip("stored credentials are unreadable", err)
		return nil, "", ackPolicy{}, false
	}
	port := 993
	if src.Port != nil {
		port = *src.Port
	}
	cfg := Config{
		Host: host, Port: port, Username: username, Folder: creds.Folder,
		TLSConfig: p.TLSConfig, AllowLoopbackPlaintext: p.AllowLoopbackPlaintext,
		MaxMessageBytes: p.MaxMessageBytes,
		Guard:           p.Guard, DisableGuard: p.DisableGuard,
	}
	if creds.OAuthRefreshToken != "" {
		provider := ResolveOAuthProvider(creds.OAuthProvider, host)
		if provider == "" {
			skip("an OAuth2 refresh token is stored but the provider cannot be determined (set oauth_provider to google or microsoft)", nil)
			return nil, "", ackPolicy{}, false
		}
		if creds.OAuthClientID == "" || creds.OAuthClientSecret == "" {
			skip("an OAuth2 refresh token is stored without the client id and secret", nil)
			return nil, "", ackPolicy{}, false
		}
		result, err := p.exchange(ctx, provider, creds)
		if err != nil {
			skip("OAuth2 token exchange failed; messages stay unseen", err)
			return nil, "", ackPolicy{}, false
		}
		cfg.AccessToken = result.AccessToken
		if result.RefreshToken != "" && result.RefreshToken != creds.OAuthRefreshToken {
			creds.OAuthRefreshToken = result.RefreshToken
			p.persistRotatedRefresh(ctx, src, creds, lease)
		}
	} else {
		if creds.Password == "" {
			skip("no mailbox password or OAuth2 refresh token is stored", nil)
			return nil, "", ackPolicy{}, false
		}
		cfg.Password = creds.Password
	}
	session, err := p.dial(ctx, cfg)
	if err != nil {
		skip("sign-in failed", err)
		return nil, "", ackPolicy{}, false
	}
	return session, username, ackPolicy{moveTo: creds.MoveToFolder, deleteAfter: creds.DeleteAfter}, true
}

// persistRotatedRefresh seals the rotated credentials back onto the
// source row. Best-effort: the exchange that produced the rotation
// already signed in, so a failed write only means the next exchange
// retries with the old token (providers usually tolerate that until
// the old token is revoked).
func (p *Poller) persistRotatedRefresh(ctx context.Context, src store.InboundSource, creds store.InboundSourceCredentials, lease *sourceLease) {
	plain, err := creds.Marshal()
	if err != nil {
		p.log().WarnContext(ctx, "imap source: marshal rotated OAuth2 credentials", "source", src.ID, "error", err)
		return
	}
	sealed, err := secret.SealWith(p.Keyring, p.Secret, plain)
	if err != nil {
		p.log().WarnContext(ctx, "imap source: seal rotated OAuth2 credentials", "source", src.ID, "error", err)
		return
	}
	if lease != nil && lease.held && !p.DisableLease {
		updated, err := p.Store.UpdateIMAPRefreshTokenFenced(ctx, src.ID, p.ownerID(), lease.gen, lease.credVersion, sealed)
		if err != nil {
			p.log().WarnContext(ctx, "imap source: persist rotated OAuth2 refresh token", "source", src.ID, "error", err)
			return
		}
		if !updated {
			p.log().WarnContext(ctx, "imap source: rotated OAuth2 refresh token fenced out (lease or credentials changed)", "source", src.ID)
			return
		}
		// The row's cred_version just moved: keep our fence current so
		// the next rotation in this lease's life fences on the new
		// version instead of being fenced out by our own write.
		lease.credVersion++
		return
	}
	if err := p.Store.UpdateInboundSourceCredentials(ctx, src.ID, sealed); err != nil {
		p.log().WarnContext(ctx, "imap source: persist rotated OAuth2 refresh token", "source", src.ID, "error", err)
	}
}

// ingest runs one unseen-search/fetch/store/flag pass on an open
// session. The watcher calls it repeatedly on the same connection;
// PollOnce calls it once per dial.
func (p *Poller) ingest(ctx context.Context, src store.InboundSource, session Session, username string, pol ackPolicy, stats *Stats) {
	log := p.log()
	uids, err := session.UnseenUIDs(ctx)
	if err != nil {
		log.ErrorContext(ctx, "imap source: search unseen", "source", src.ID, "error", err)
		return
	}
	if len(uids) > p.maxPerPoll() {
		uids = uids[:p.maxPerPoll()]
	}
	maxBytes := Config{MaxMessageBytes: p.MaxMessageBytes}.maxMessageBytes()
	var lastUID uint32
	anyStored := false
	for _, uid := range uids {
		if ctx.Err() != nil {
			break
		}
		raw, err := session.Fetch(ctx, uid)
		if err != nil {
			// A protocol error may desync the stream; abandon this
			// source's pass (the message stays unseen) instead of
			// sending further commands on a broken connection.
			log.ErrorContext(ctx, "imap source: fetch", "source", src.ID, "uid", uid, "error", err)
			stats.Failed++
			break
		}
		if len(raw) == 0 || int64(len(raw)) > maxBytes {
			log.WarnContext(ctx, "imap source: message not ingested (empty or over size limit); left unseen",
				"source", src.ID, "uid", uid, "bytes", len(raw))
			stats.Failed++
			continue
		}
		recipients := RecipientsFor(raw, username)
		if len(recipients) == 0 {
			log.WarnContext(ctx, "imap source: no envelope recipient could be derived; left unseen",
				"source", src.ID, "uid", uid)
			stats.Failed++
			continue
		}
		// Store before acknowledge: \Seen is set only after this
		// commits. A duplicate (byte-identical retry or same content
		// fingerprint) returns its existing row and is flagged too —
		// the earlier ack simply never landed.
		_, dup, err := inbound.AcceptPushed(ctx, p.Store, src.ProjectID, store.InboundSourceIMAP, recipients, raw, "", "")
		if err != nil {
			log.ErrorContext(ctx, "imap source: store message; left unseen for retry",
				"source", src.ID, "uid", uid, "error", err)
			stats.Failed++
			continue
		}
		if err := pol.acknowledge(ctx, session, uid); err != nil {
			log.ErrorContext(ctx, "imap source: message stored but acknowledgement failed; next poll dedupes and retries",
				"source", src.ID, "uid", uid, "error", err)
			stats.Failed++
			break
		}
		if dup {
			stats.Duplicates++
		} else {
			stats.Ingested++
		}
		anyStored = true
		lastUID = uid
	}
	if anyStored {
		if err := p.Store.TouchInboundSource(ctx, src.ID); err != nil {
			log.WarnContext(ctx, "imap source: touch", "source", src.ID, "error", err)
		}
	}
	if lastUID != 0 {
		cursor := fmt.Sprintf("%d:%d", session.UIDValidity(), lastUID)
		if err := p.Store.UpdateInboundSourceCursor(ctx, src.ID, cursor); err != nil {
			log.WarnContext(ctx, "imap source: update cursor", "source", src.ID, "error", err)
		}
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// RecipientsFor derives envelope recipients for a pulled message.
// IMAP carries no envelope, so in order: Delivered-To / X-Original-To
// header addresses, then the parsed To addresses, then the mailbox
// username itself when it is an email address. Deduped,
// case-insensitively, first occurrence wins. Empty means the caller
// must not store (and must not flag) the message.
func RecipientsFor(raw []byte, username string) []string {
	parsed := inbound.Parse(raw)
	var out []string
	seen := map[string]bool{}
	add := func(addr string) {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			return
		}
		k := strings.ToLower(addr)
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, addr)
	}
	headerValues := func(name string) []string {
		var vals []string
		for _, h := range parsed.Headers {
			if strings.EqualFold(h["name"], name) {
				vals = append(vals, h["value"])
			}
		}
		return vals
	}
	addList := func(values ...string) {
		for _, v := range values {
			list, err := mail.ParseAddressList(v)
			if err != nil {
				// A bare, unparseable token with an @ is better than
				// dropping the only recipient hint entirely.
				if strings.Count(strings.TrimSpace(v), "@") == 1 && !strings.ContainsAny(v, " \t<>") {
					add(v)
				}
				continue
			}
			for _, a := range list {
				add(a.Address)
			}
		}
	}
	// Delivered-To/X-Original-To name the envelope recipient the
	// receiving server recorded; when either is present it is the
	// envelope, and the author-visible To (which may list people
	// other than the mailbox's recipient) is not added. parsed.Headers
	// keeps mail.Header's canonical names.
	for _, name := range []string{"Delivered-To", "X-Original-To"} {
		addList(headerValues(name)...)
	}
	if len(out) == 0 {
		// inbound.Parse already parsed To into bare addresses.
		for _, addr := range parsed.To {
			add(addr)
		}
	}
	if len(out) == 0 && isEmailLike(username) {
		add(username)
	}
	return out
}

func isEmailLike(s string) bool {
	s = strings.TrimSpace(s)
	if strings.Count(s, "@") != 1 || strings.ContainsAny(s, " \t<>") {
		return false
	}
	local, domain, _ := strings.Cut(s, "@")
	return local != "" && domain != "" && strings.Contains(domain, ".")
}
