// Package jmppoll is the JMAP pull loop: enabled jmap inbound
// sources are delta-synced through internal/jmap into the same
// store-before-acknowledge inbound path the IMAP poller uses. The
// per-source cursor (JMAP state token) advances only after every
// pulled message is committed, so a crash or a mid-batch failure
// re-fetches the same page next pass. Sources are claimed through
// the Postgres lease the IMAP poller uses (the lease columns and
// store methods are source-generic despite their IMAP names), so
// only one replica polls a given mailbox at a time.
package jmppoll

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/Dvorinka/herald/internal/egress"
	"github.com/Dvorinka/herald/internal/imap"
	"github.com/Dvorinka/herald/internal/inbound"
	"github.com/Dvorinka/herald/internal/jmap"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

// DefaultInterval is the poll cadence when Interval is unset.
const DefaultInterval = time.Minute

const defaultLeaseTTL = 90 * time.Second

// Poller drains jmap inbound sources on a ticker. The zero value is
// usable via New; fields with zero values take the defaults noted.
type Poller struct {
	Store   *store.Store
	Secret  secret.Key
	Keyring *secret.Keyring
	Log     *slog.Logger

	// HTTPClient rides the operator SSRF guard when set (wired in
	// cmd/herald); nil uses jmap's default client.
	HTTPClient *http.Client
	// MaxMessageBytes bounds one pulled message; 0 uses the instance
	// inbound default via MaxBytesOrDefault semantics of jmap.
	MaxMessageBytes int64
	// Interval is the ticker period; 0 uses DefaultInterval.
	Interval time.Duration
	// LeaseTTL is how long a source lease is held per sync pass.
	LeaseTTL time.Duration
	// OwnerID identifies this replica in the lease table; empty
	// generates host-random once.
	OwnerID string
	// DisableLease skips Postgres lease acquisition (tests only).
	DisableLease bool
	// AllowInsecureHTTP permits http:// JMAP endpoints (tests/LAN
	// only; production validation requires https at the API).
	AllowInsecureHTTP bool
	// MaxConcurrentSources bounds simultaneous syncs; 0 uses 4.
	MaxConcurrentSources int

	mu     sync.Mutex
	owner  string
	active map[string]bool
}

// New builds a Poller over the store with the given sealing key.
func New(st *store.Store, key secret.Key, log *slog.Logger) *Poller {
	return &Poller{Store: st, Secret: key, Log: log, active: map[string]bool{}}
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

func (p *Poller) leaseTTL() time.Duration {
	if p.LeaseTTL > 0 {
		return p.LeaseTTL
	}
	return defaultLeaseTTL
}

func (p *Poller) maxConcurrentSources() int {
	if p.MaxConcurrentSources > 0 {
		return p.MaxConcurrentSources
	}
	return 4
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

// claimLocal marks a source as managed by this Poller in-process, so
// one replica never syncs the same mailbox twice concurrently.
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

// Stats summarizes one PollOnce pass.
type Stats struct {
	Sources  int
	Ingested int
	Failed   int
}

// Run polls once immediately, then on the interval until ctx ends.
func (p *Poller) Run(ctx context.Context) {
	p.PollOnce(ctx)
	t := time.NewTicker(p.interval())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p.PollOnce(ctx)
		}
	}
}

// PollOnce syncs every enabled jmap source once, bounded-concurrently.
func (p *Poller) PollOnce(ctx context.Context) Stats {
	log := p.log()
	sources, err := p.Store.ListEnabledInboundSourcesByType(ctx, store.InboundSourceJMAP)
	if err != nil {
		log.ErrorContext(ctx, "jmap poll: list sources", "error", err)
		return Stats{}
	}
	stats := Stats{Sources: len(sources)}
	if len(sources) == 0 {
		return stats
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, p.maxConcurrentSources())
	for _, src := range sources {
		src := src
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			n, err := p.syncSource(ctx, src)
			mu.Lock()
			defer mu.Unlock()
			stats.Ingested += n
			if err != nil {
				stats.Failed++
				log.ErrorContext(ctx, "jmap source: sync failed", "source", src.ID, "error", err)
			}
		}()
	}
	wg.Wait()
	if stats.Ingested > 0 || stats.Failed > 0 {
		log.InfoContext(ctx, "jmap poll pass", "sources", stats.Sources, "ingested", stats.Ingested, "failed", stats.Failed)
	}
	return stats
}

// syncSource runs one delta sync for a source under its lease.
// Store-before-cursor is inherited from jmap.Poller: the saved
// cursor only advances after StoreMessage succeeds for every
// message in the page, and StoreMessage commits before returning.
func (p *Poller) syncSource(ctx context.Context, src store.InboundSource) (int, error) {
	ctx = egress.WithScope(ctx, src.ProjectID)
	if !p.claimLocal(src.ID) {
		return 0, nil
	}
	defer p.releaseLocal(src.ID)
	if !p.DisableLease {
		gen, ok, err := p.Store.AcquireIMAPLease(ctx, src.ID, p.ownerID(), p.leaseTTL())
		if err != nil {
			return 0, err
		}
		if !ok {
			return 0, nil // another replica owns this mailbox
		}
		defer func() { _ = p.Store.ReleaseIMAPLease(ctx, src.ID, p.ownerID(), gen) }()
	}
	if src.Host == nil || *src.Host == "" {
		return 0, fmt.Errorf("jmap source has no host")
	}
	plain, err := secret.OpenWith(p.Keyring, p.Secret, src.CredentialsEncrypted)
	if err != nil {
		return 0, fmt.Errorf("jmap source credentials cannot be read with this instance key: %w", err)
	}
	creds, err := store.UnmarshalInboundSourceCredentials(plain)
	if err != nil {
		return 0, err
	}
	username := ""
	if src.Username != nil {
		username = *src.Username
	}
	client, err := jmap.New(jmap.Config{
		BaseURL:           *src.Host,
		AccessToken:       creds.AccessToken,
		Username:          username,
		Password:          creds.Password,
		HTTPClient:        p.HTTPClient,
		AllowInsecureHTTP: p.AllowInsecureHTTP,
	})
	if err != nil {
		return 0, err
	}
	session, err := client.DiscoverSession(ctx)
	if err != nil {
		return 0, err
	}
	accountID := creds.AccountID
	if accountID == "" {
		accountID = session.MailAccountID()
	}
	if accountID == "" {
		return 0, fmt.Errorf("jmap session has no primary mail account and none is configured")
	}
	sessionUsername := session.Username
	if sessionUsername == "" {
		sessionUsername = username
	}
	poller := &jmap.Poller{
		Client:   client,
		MaxBytes: p.MaxMessageBytes,
		StoreMessage: func(ctx context.Context, _ jmap.EmailMeta, raw []byte) error {
			recipients := imap.RecipientsFor(raw, sessionUsername)
			if len(recipients) == 0 {
				return fmt.Errorf("jmap message has no derivable envelope recipient")
			}
			_, _, err := inbound.AcceptPushed(ctx, p.Store, src.ProjectID, store.InboundSourceJMAP, recipients, raw, "", "")
			return err
		},
		SaveCursor: func(ctx context.Context, state string) error {
			return p.Store.UpdateInboundSourceCursor(ctx, src.ID, state)
		},
	}
	_, n, err := poller.SyncOnce(ctx, accountID, creds.MailboxID, src.Cursor)
	if n > 0 {
		if terr := p.Store.TouchInboundSource(ctx, src.ID); terr != nil {
			p.log().WarnContext(ctx, "jmap source: touch", "source", src.ID, "error", terr)
		}
	}
	return n, err
}
