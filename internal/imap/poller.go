package imap

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"strings"
	"sync"
	"time"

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
	Store  *store.Store
	Secret secret.Key
	Log    *slog.Logger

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
}

func New(st *store.Store, key secret.Key, log *slog.Logger) *Poller {
	return &Poller{Store: st, Secret: key, Log: log}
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
	log := p.log()
	for ctx.Err() == nil {
		session, username, ok := p.openSource(ctx, src, &Stats{})
		if !ok {
			return
		}
		if !session.SupportsIDLE() {
			session.Close()
			return
		}
		var stats Stats
		idleErr := error(nil)
		for ctx.Err() == nil {
			p.ingest(ctx, src, session, username, &stats)
			if ctx.Err() != nil {
				break
			}
			_, idleErr = session.Idle(ctx, p.interval())
			if idleErr != nil {
				break
			}
			// Woke or timed out: loop ingests again immediately.
		}
		session.Close()
		if ctx.Err() != nil {
			return
		}
		if idleErr != nil {
			log.WarnContext(ctx, "imap idle: wait failed; reconnecting after the poll interval", "source", src.ID, "error", idleErr)
			select {
			case <-ctx.Done():
				return
			case <-time.After(p.interval()):
			}
		}
		if fresh, err := p.Store.GetInboundSource(ctx, src.ProjectID, src.ID); err == nil {
			src = fresh
		} else if ctx.Err() == nil {
			log.WarnContext(ctx, "imap idle: re-read source before reconnect", "source", src.ID, "error", err)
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
	var stats Stats
	session, username, ok := p.openSource(ctx, src, &stats)
	if !ok {
		return stats
	}
	defer session.Close()
	p.ingest(ctx, src, session, username, &stats)
	return stats
}

// openSource resolves one source's sign-in and dials it. With an OAuth2
// refresh token stored it exchanges the token first (XOAUTH2) and
// persists a rotated refresh token best-effort; without one it signs
// in with the stored mailbox password. A skip is logged and counted.
func (p *Poller) openSource(ctx context.Context, src store.InboundSource, stats *Stats) (Session, string, bool) {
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
		return nil, "", false
	}
	plain, err := secret.Open(p.Secret, src.CredentialsEncrypted)
	if err != nil {
		skip("stored credentials cannot be decrypted with this instance key", err)
		return nil, "", false
	}
	creds, err := store.UnmarshalInboundSourceCredentials(plain)
	if err != nil {
		skip("stored credentials are unreadable", err)
		return nil, "", false
	}
	port := 993
	if src.Port != nil {
		port = *src.Port
	}
	cfg := Config{
		Host: host, Port: port, Username: username,
		TLSConfig: p.TLSConfig, AllowLoopbackPlaintext: p.AllowLoopbackPlaintext,
		MaxMessageBytes: p.MaxMessageBytes,
	}
	if creds.OAuthRefreshToken != "" {
		provider := ResolveOAuthProvider(creds.OAuthProvider, host)
		if provider == "" {
			skip("an OAuth2 refresh token is stored but the provider cannot be determined (set oauth_provider to google or microsoft)", nil)
			return nil, "", false
		}
		if creds.OAuthClientID == "" || creds.OAuthClientSecret == "" {
			skip("an OAuth2 refresh token is stored without the client id and secret", nil)
			return nil, "", false
		}
		result, err := p.exchange(ctx, provider, creds)
		if err != nil {
			skip("OAuth2 token exchange failed; messages stay unseen", err)
			return nil, "", false
		}
		cfg.AccessToken = result.AccessToken
		if result.RefreshToken != "" && result.RefreshToken != creds.OAuthRefreshToken {
			creds.OAuthRefreshToken = result.RefreshToken
			p.persistRotatedRefresh(ctx, src, creds)
		}
	} else {
		if creds.Password == "" {
			skip("no mailbox password or OAuth2 refresh token is stored", nil)
			return nil, "", false
		}
		cfg.Password = creds.Password
	}
	session, err := p.dial(ctx, cfg)
	if err != nil {
		skip("sign-in failed", err)
		return nil, "", false
	}
	return session, username, true
}

// persistRotatedRefresh seals the rotated credentials back onto the
// source row. Best-effort: the exchange that produced the rotation
// already signed in, so a failed write only means the next exchange
// retries with the old token (providers usually tolerate that until
// the old token is revoked).
func (p *Poller) persistRotatedRefresh(ctx context.Context, src store.InboundSource, creds store.InboundSourceCredentials) {
	plain, err := creds.Marshal()
	if err != nil {
		p.log().WarnContext(ctx, "imap source: marshal rotated OAuth2 credentials", "source", src.ID, "error", err)
		return
	}
	sealed, err := secret.Seal(p.Secret, plain)
	if err != nil {
		p.log().WarnContext(ctx, "imap source: seal rotated OAuth2 credentials", "source", src.ID, "error", err)
		return
	}
	if err := p.Store.UpdateInboundSourceCredentials(ctx, src.ID, sealed); err != nil {
		p.log().WarnContext(ctx, "imap source: persist rotated OAuth2 refresh token", "source", src.ID, "error", err)
	}
}

// ingest runs one unseen-search/fetch/store/flag pass on an open
// session. The watcher calls it repeatedly on the same connection;
// PollOnce calls it once per dial.
func (p *Poller) ingest(ctx context.Context, src store.InboundSource, session Session, username string, stats *Stats) {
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
		if err := session.MarkSeen(ctx, uid); err != nil {
			log.ErrorContext(ctx, "imap source: message stored but flagging failed; next poll dedupes and flags",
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
