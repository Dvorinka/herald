package imap

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/mail"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/inbound"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

// Poll cadence and batch size. Polling (not IDLE) is this slice's
// design: one connection per source per pass, at most DefaultMaxPerPoll
// messages ingested per source per pass, oldest unseen first.
const (
	DefaultInterval   = time.Minute
	DefaultMaxPerPoll = 50
)

// Poller polls every enabled imap source on an interval. Failures are
// per-source and per-message: one bad mailbox (or bad credentials)
// logs and is skipped, and a message whose store failed is left
// unseen so the next poll retries it. The poller never logs mailbox
// passwords or message bodies.
type Poller struct {
	Store  *store.Store
	Secret secret.Key
	Log    *slog.Logger

	Interval               time.Duration // 0: DefaultInterval
	MaxPerPoll             int           // 0: DefaultMaxPerPoll
	MaxMessageBytes        int64         // 0: client's default (40 MiB)
	AllowLoopbackPlaintext bool          // dev/test loopback hosts only; see Config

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

func (p *Poller) dial(ctx context.Context, cfg Config) (Session, error) {
	if p.DialFunc != nil {
		return p.DialFunc(ctx, cfg)
	}
	return Dial(ctx, cfg)
}

// Run polls once at startup (catching up after downtime), then on
// the interval, like the retention sweeper.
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

// Stats summarises one PollOnce pass.
type Stats struct {
	Sources    int
	Ingested   int // stored new rows
	Duplicates int // already stored (flagged anyway: the ack had not landed)
	Failed     int // per-message store/fetch failures left unseen
	Skipped    int // sources skipped (bad config/credentials)
}

// PollOnce polls every enabled imap source across projects. It
// returns an error only when the source list itself cannot be read.
func (p *Poller) PollOnce(ctx context.Context) (Stats, error) {
	var stats Stats
	sources, err := p.Store.ListEnabledInboundSourcesByType(ctx, store.InboundSourceIMAP)
	if err != nil {
		p.log().ErrorContext(ctx, "imap poll: list sources", "error", err)
		return stats, err
	}
	stats.Sources = len(sources)
	for _, src := range sources {
		if ctx.Err() != nil {
			break
		}
		p.pollSource(ctx, src, &stats)
	}
	if stats.Ingested > 0 || stats.Duplicates > 0 || stats.Failed > 0 {
		p.log().InfoContext(ctx, "imap poll", "sources", stats.Sources,
			"ingested", stats.Ingested, "duplicates", stats.Duplicates,
			"failed", stats.Failed, "skipped_sources", stats.Skipped)
	}
	return stats, nil
}

func (p *Poller) pollSource(ctx context.Context, src store.InboundSource, stats *Stats) {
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
		return
	}
	plain, err := secret.Open(p.Secret, src.CredentialsEncrypted)
	if err != nil {
		skip("stored credentials cannot be decrypted with this instance key", err)
		return
	}
	creds, err := store.UnmarshalInboundSourceCredentials(plain)
	if err != nil {
		skip("stored credentials are unreadable", err)
		return
	}
	if creds.Password == "" {
		skip("no mailbox password is stored", nil)
		return
	}
	port := 993
	if src.Port != nil {
		port = *src.Port
	}
	cfg := Config{
		Host: host, Port: port, Username: username, Password: creds.Password,
		TLSConfig: p.TLSConfig, AllowLoopbackPlaintext: p.AllowLoopbackPlaintext,
		MaxMessageBytes: p.MaxMessageBytes,
	}
	session, err := p.dial(ctx, cfg)
	if err != nil {
		skip("sign-in failed", err)
		return
	}
	defer session.Close()

	uids, err := session.UnseenUIDs(ctx)
	if err != nil {
		log.ErrorContext(ctx, "imap source: search unseen", "source", src.ID, "error", err)
		return
	}
	if len(uids) > p.maxPerPoll() {
		uids = uids[:p.maxPerPoll()]
	}
	maxBytes := cfg.maxMessageBytes()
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
