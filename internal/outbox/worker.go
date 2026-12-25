// Package outbox drains queued email rows. Rows are the queue: claiming,
// retrying and delivery state all happen in Postgres.
package outbox

import (
	"bytes"
	"context"
	"crypto"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/mail"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Dvorinka/herald/internal/mailproto/dkim"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/Dvorinka/herald/internal/bounce"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

// ProviderObserver receives one outcome per provider handoff attempt
// so the API's Prometheus registry can count attempts and send
// durations without outbox importing the api package. Outcomes are
// "sent", "transient_error", "permanent_error" and "suppressed" (a
// recipient suppressed between attempts, never handed off).
type ProviderObserver interface {
	ObserveProviderAttempt(providerName, outcome string, d time.Duration)
}

type Worker struct {
	store         *store.Store
	provider      provider.Provider
	log           *slog.Logger
	secretKey     secret.Key
	bounceDomain  string
	publicURL     string
	directHELO    string
	directProxy   string
	directBind    string
	directBinds   []string
	interval      time.Duration
	health        *providerHealth
	tracer        trace.Tracer
	concurrency   int
	observer      ProviderObserver
	providerCache *providerCache
	dkimCache     *dkimSignerCache
}

// defaultDeliveryConcurrency bounds how many claimed emails one worker
// delivers at the same time. One claim loop used to walk the whole
// per-message commit chain (claim, suppression recheck, handoff,
// mark-sent) strictly sequentially, so a single worker sustained only
// ~46-64 sends/s on a 16-core host: the chain is database-commit-bound,
// not provider-bound (docs/load-testing.md). Delivering a claimed batch
// concurrently overlaps those handoffs. Eight matches the loop count that
// cleared 100/s in the load harness while staying conservative for the
// 2 vCPU reference host; like DirectPerDestinationConcurrency it is a
// named constant with no env override. The batch outcome commit
// (CommitSendOutcomes) is what bounds the commit count per batch: one
// transaction for every outcome write of the batch, with each email
// staying 'sending' until it lands so a lost commit replays through
// the lease instead of losing a decided outcome.
const defaultDeliveryConcurrency = 8

// WorkerOption customizes a Worker at construction.
type WorkerOption func(*Worker)

// WithDirectHELO sets the fallback EHLO name for direct-delivery
// provider rows that carry no HELO of their own (the row's helo wins).
func WithDirectHELO(helo string) WorkerOption {
	return func(w *Worker) { w.directHELO = helo }
}

// WithDirectProxy routes direct-delivery MX connections through the
// given socks5:// or http(s):// proxy URL (instance config).
func WithDirectProxy(proxy string) WorkerOption {
	return func(w *Worker) { w.directProxy = proxy }
}

// WithDirectBind binds direct-delivery dials to the given local
// address (instance config).
func WithDirectBind(addr string) WorkerOption {
	return func(w *Worker) { w.directBind = addr }
}

// WithDirectLocalAddrs round-robins direct-delivery dials across
// the given source-address pool (instance config).
func WithDirectLocalAddrs(addrs []string) WorkerOption {
	return func(w *Worker) { w.directBinds = addrs }
}

// WithDeliveryConcurrency bounds how many claimed emails ProcessOnce
// delivers at once. Values below 1 are clamped to 1, which restores the
// exact sequential one-email-at-a-time behaviour.
func WithDeliveryConcurrency(n int) WorkerOption {
	return func(w *Worker) {
		if n < 1 {
			n = 1
		}
		w.concurrency = n
	}
}

// WithMetricsObserver wires the Prometheus provider-attempt observer
// (see ProviderObserver). Nil leaves attempts uncounted.
func WithMetricsObserver(o ProviderObserver) WorkerOption {
	return func(w *Worker) { w.observer = o }
}

// WithTracerProvider traces each claimed email's send (see ProcessOnce).
// A nil provider leaves the no-op tracer in place, which is also the
// default when no option is passed.
func WithTracerProvider(tp trace.TracerProvider) WorkerOption {
	return func(w *Worker) {
		if tp != nil {
			w.tracer = tp.Tracer("herald/outbox")
		}
	}
}

func NewWorker(st *store.Store, p provider.Provider, log *slog.Logger, secretKey secret.Key, bounceDomain string, publicURL string, opts ...WorkerOption) *Worker {
	w := &Worker{store: st, provider: p, log: log, secretKey: secretKey, bounceDomain: bounceDomain, publicURL: publicURL, interval: time.Second, health: newProviderHealth(), tracer: trace.NewNoopTracerProvider().Tracer("herald/outbox"), concurrency: defaultDeliveryConcurrency, providerCache: newProviderCache(maxCachedProviders), dkimCache: newDKIMSignerCache(maxCachedDKIMSigners)}
	for _, opt := range opts {
		opt(w)
	}
	return w
}

// Close releases the cached DB-configured provider adapters (closing any
// that hold pooled connections) and drops the parsed DKIM signers.
// Idempotent; a Worker closed here is not expected to send again, and its
// caches would rebuild on demand if one did.
func (w *Worker) Close() {
	if w.providerCache != nil {
		w.providerCache.close()
	}
}

func (w *Worker) Run(ctx context.Context) {
	defer w.Close()
	for {
		for {
			processed, err := w.ProcessOnce(ctx)
			if err != nil {
				w.log.ErrorContext(ctx, "outbox pass", "error", err)
			}
			if !processed || ctx.Err() != nil {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(w.interval):
		}
	}
}

// claimLabel is the provider name recorded on the claim: the instance
// provider's, or "none" when every domain selects its own provider row
// and the label is only a fallback default.
func (w *Worker) claimLabel() string {
	if w.provider != nil {
		return w.provider.Name()
	}
	return "none"
}

// deliverClaimed runs one claimed email through suppression recheck,
// provider resolution and handoff, and returns the outcome it decided
// without writing it: the caller commits the whole delivery batch's
// outcomes in one transaction (CommitSendOutcomes), so a batch costs one
// commit for its outcome writes instead of two or three per email. Until
// that commit the email stays 'sending', so a crash or a failed commit
// leaves it reclaimable through the lease — a handoff that succeeded in
// the batch may be replayed, which delivery already allowed. A non-nil
// error is an abort before any outcome was decided (a store read
// failure, a cancelled handoff): the outcome is discarded and the row
// likewise stays 'sending' for reclaim.
func (w *Worker) deliverClaimed(ctx context.Context, e store.Email, label string) (store.SendOutcome, error) {
	// One span per claimed email covers the suppression recheck, provider
	// resolution and the handoff itself; the provider inherits this
	// context. The no-op tracer (tracing unconfigured) ends spans that
	// record nothing.
	ctx, span := w.tracer.Start(ctx, "herald.outbox.send")
	defer span.End()
	if span.IsRecording() {
		span.SetAttributes(
			attribute.String("herald.email_id", e.ID),
			attribute.String("herald.project_id", e.ProjectID),
			attribute.String("herald.provider", label),
			attribute.Int("herald.attempts", e.Attempts),
		)
	}
	oc, err := w.send(ctx, e)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		span.RecordError(err)
		return store.SendOutcome{}, err
	}
	return oc, nil
}

// processOne is the sequential path: claim one email and deliver it.
func (w *Worker) processOne(ctx context.Context) (bool, error) {
	label := w.claimLabel()
	e, claimed, err := w.store.ClaimEmail(ctx, label)
	if err != nil {
		return false, err
	}
	if !claimed {
		return false, nil
	}
	oc, err := w.deliverClaimed(ctx, e, label)
	if err != nil {
		return true, err
	}
	return true, w.store.CommitSendOutcomes(ctx, []store.SendOutcome{oc})
}

// ProcessOnce claims one batch of due emails — up to the worker's
// delivery concurrency (defaultDeliveryConcurrency unless overridden),
// the batch size K — in a single store transaction, delivers the
// batch concurrently through the pool, and reports whether any email
// was claimed. The store's batch claim applies the single-claim
// ordering (transactional before broadcast, FIFO within a class) and
// the direct per-destination cap against committed in-flight sends and
// the batch's own earlier picks, exactly as repeated sequential claims
// would; a claimed email's own failover chain is still walked in order
// inside its goroutine, and the suppression check still precedes every
// handoff. Outcome writes (events, terminal transitions, health
// mirrors) are committed once for the whole batch after the pool
// drains; until then the claimed rows stay 'sending', so a cancelled
// or crashed batch replays through the lease exactly as an uncommitted
// claim always has. The pass is exactly one batch: Run loops ProcessOnce while
// it reports claimed work, as it did with the claiming loop. Cancelling
// ctx aborts the batch claim and the in-flight handoffs; emails claimed
// but not yet handed off stay in 'sending' and become claimable again
// through the existing two-minute lease reclaim in the claim,
// unchanged. With concurrency 1 this is processOne.
func (w *Worker) ProcessOnce(ctx context.Context) (bool, error) {
	if w.concurrency <= 1 {
		return w.processOne(ctx)
	}
	label := w.claimLabel()
	batch, err := w.store.ClaimEmails(ctx, label, w.concurrency)
	if err != nil {
		return false, err
	}
	if len(batch) == 0 {
		return false, nil
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error
	var outcomes []store.SendOutcome
	for _, e := range batch {
		wg.Add(1)
		go func(e store.Email) {
			defer wg.Done()
			oc, err := w.deliverClaimed(ctx, e, label)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
				return
			}
			// Completion order, so the batch commit applies provider
			// health mirrors in the order the handoffs finished.
			outcomes = append(outcomes, oc)
		}(e)
	}
	wg.Wait()
	if len(outcomes) > 0 {
		if err := w.store.CommitSendOutcomes(ctx, outcomes); err != nil {
			errs = append(errs, err)
		}
	}
	return true, errors.Join(errs...)
}

func recipientAddrs(recs []store.Recipient, kinds ...string) []string {
	want := map[string]bool{}
	for _, k := range kinds {
		want[k] = true
	}
	var out []string
	for _, r := range recs {
		if want[r.Kind] {
			out = append(out, r.Address)
		}
	}
	return out
}

// directWarmupDomains returns the deduplicated lower-case recipient domains.
func directWarmupDomains(to, cc, bcc []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, rcpt := range append(append(append([]string{}, to...), cc...), bcc...) {
		at := strings.LastIndex(rcpt, "@")
		if at < 1 || at == len(rcpt)-1 {
			continue
		}
		domain := strings.ToLower(strings.TrimSpace(rcpt[at+1:]))
		if domain != "" && !seen[domain] {
			seen[domain] = true
			out = append(out, domain)
		}
	}
	return out
}

// directWarmupIPs normalizes the direct source-IP pool into schedule targets.
func directWarmupIPs(pool []string, single string) []string {
	source := pool
	if len(source) == 0 && single != "" {
		source = []string{single}
	}
	seen := map[string]bool{}
	var out []string
	for _, raw := range source {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		host := v
		if h, _, err := net.SplitHostPort(v); err == nil {
			host = h
		} else {
			host = strings.Trim(v, "[]")
		}
		if ip := net.ParseIP(host); ip != nil {
			host = ip.String()
		}
		if host != "" && !seen[host] {
			seen[host] = true
			out = append(out, host)
		}
	}
	return out
}

func envelopeSender(from string) (string, string, error) {
	a, err := mail.ParseAddress(from)
	if err != nil {
		return "", "", err
	}
	at := strings.LastIndex(a.Address, "@")
	if at < 1 || at == len(a.Address)-1 {
		return "", "", fmt.Errorf("sender %q has no domain", a.Address)
	}
	return a.Address, strings.ToLower(a.Address[at+1:]), nil
}

// resolvedProvider is the transport one email will use, in ROADMAP §4.3
// order: the sending domain's selected provider row, else the project's
// default provider row, else the instance provider from the environment.
type resolvedProvider struct {
	provider provider.Provider
	name     string
	id       string
	domain   *store.Domain
}

// errProviderUnusable marks configuration problems (no provider, unreadable
// credentials, invalid stored config): the email fails permanently instead
// of retrying. Database read failures are returned plain and the claimed
// row becomes claimable again, as with other store errors in send.
var errProviderUnusable = errors.New("provider unusable")

// providerCandidate is one delivery attempt target: a built provider, or
// the configuration failure that kept it from being built (a missing row
// or unreadable credentials, always wrapping errProviderUnusable). In a
// failover chain an unusable entry is skipped for the next one; as the
// only candidate it fails the email permanently, as before chains.
type providerCandidate struct {
	resolvedProvider
	err error
}

// resolveCandidates resolves the ordered providers one claim may hand off
// to, in ROADMAP §4.3 order: the sending domain's failover chain when it
// has one (first entry primary), else the domain's selected provider row,
// else the project's default provider row, else the instance provider.
// A store read failure returns plain (the claimed row becomes claimable
// again); per-candidate configuration failures ride on the candidate.
func (w *Worker) resolveCandidates(ctx context.Context, e store.Email, senderDomain string) ([]providerCandidate, error) {
	var dom *store.Domain
	if d, err := w.store.DomainByName(ctx, e.ProjectID, senderDomain); err == nil {
		dom = &d
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	label := "none"
	if dom != nil && dom.Provider != nil && *dom.Provider != "" {
		label = *dom.Provider
	}
	rowCandidate := func(row store.Provider) providerCandidate {
		p, err := w.buildProvider(row)
		if err != nil {
			return providerCandidate{resolvedProvider: resolvedProvider{name: row.Type, id: row.ID, domain: dom}, err: err}
		}
		return providerCandidate{resolvedProvider: resolvedProvider{provider: p, name: row.Type, id: row.ID, domain: dom}}
	}
	if dom != nil && len(dom.ProviderChain) > 0 {
		chain := dom.ProviderChain
		if len(chain) > store.MaxProviderChainLength {
			chain = chain[:store.MaxProviderChainLength]
		}
		candidates := make([]providerCandidate, 0, len(chain))
		for _, id := range chain {
			row, err := w.store.GetProvider(ctx, e.ProjectID, id)
			if errors.Is(err, store.ErrNotFound) {
				candidates = append(candidates, providerCandidate{
					resolvedProvider: resolvedProvider{name: label, id: id, domain: dom},
					err:              fmt.Errorf("%w: the domain's chain provider %s no longer exists", errProviderUnusable, id),
				})
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("read chain provider: %w", err)
			}
			candidates = append(candidates, rowCandidate(row))
		}
		return candidates, nil
	}
	if dom != nil && dom.ProviderID != nil {
		row, err := w.store.GetProvider(ctx, e.ProjectID, *dom.ProviderID)
		if errors.Is(err, store.ErrNotFound) {
			return []providerCandidate{{resolvedProvider: resolvedProvider{name: label, domain: dom}, err: fmt.Errorf("%w: the domain's provider no longer exists", errProviderUnusable)}}, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read domain provider: %w", err)
		}
		return []providerCandidate{rowCandidate(row)}, nil
	}
	// Step 3: the project's default provider row.
	defaultID, err := w.store.ProjectDefaultProviderID(ctx, e.ProjectID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("read project default provider: %w", err)
	}
	if defaultID != nil {
		row, err := w.store.GetProvider(ctx, e.ProjectID, *defaultID)
		if errors.Is(err, store.ErrNotFound) {
			return []providerCandidate{{resolvedProvider: resolvedProvider{name: label, domain: dom}, err: fmt.Errorf("%w: the project default provider no longer exists", errProviderUnusable)}}, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read project default provider: %w", err)
		}
		return []providerCandidate{rowCandidate(row)}, nil
	}
	if w.provider != nil {
		return []providerCandidate{{resolvedProvider: resolvedProvider{provider: w.provider, name: w.provider.Name(), domain: dom}}}, nil
	}
	return []providerCandidate{{resolvedProvider: resolvedProvider{name: label, domain: dom}, err: fmt.Errorf("%w: no outbound provider is configured for this domain", errProviderUnusable)}}, nil
}

// failoverEvent builds the chain-attempt event for one candidate that
// did not (or will not) deliver: why, and what happens next. The winning
// candidate is named by the email.sent event itself. send appends it to
// the outcome; the batch commit writes it with the rest of the timeline.
func failoverEvent(e store.Email, cand providerCandidate, position int, outcome, detail string, cause error) store.PendingEvent {
	data := map[string]any{
		"detail":         detail,
		"attempt":        e.Attempts,
		"provider":       cand.name,
		"chain_position": position,
		"outcome":        outcome,
	}
	if cand.id != "" {
		data["provider_id"] = cand.id
	}
	if cause != nil {
		data["response"] = cause.Error()
	}
	return store.PendingEvent{Type: "email.failover", Data: data}
}

// buildProvider returns the cached adapter for a DB-configured provider
// row, building (decrypting credentials, constructing the adapter) only on
// a cache miss. The key carries the row's UpdatedAt, so a provider update
// builds fresh with the new credentials while unchanged rows reuse the
// same adapter — and its connection pool — across every send. A nil cache
// (a Worker not built via NewWorker) builds uncached, as before.
func (w *Worker) buildProvider(row store.Provider) (provider.Provider, error) {
	if w.providerCache == nil {
		return w.buildProviderUncached(row)
	}
	return w.providerCache.getOrBuild(providerCacheKeyFor(row), func() (provider.Provider, error) {
		return w.buildProviderUncached(row)
	})
}

func (w *Worker) buildProviderUncached(row store.Provider) (provider.Provider, error) {
	plain, err := secret.Open(w.secretKey, row.CredentialsEncrypted)
	if err != nil {
		return nil, fmt.Errorf("%w: provider credentials cannot be read with this instance key", errProviderUnusable)
	}
	creds, err := store.UnmarshalProviderCredentials(plain)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errProviderUnusable, err)
	}
	switch row.Type {
	case "ses":
		region := ""
		if row.Region != nil {
			region = *row.Region
		}
		p, err := provider.NewSES(region, creds.AccessKeyID, creds.SecretAccessKey)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errProviderUnusable, err)
		}
		return p, nil
	case "smtp":
		host := ""
		if row.Host != nil {
			host = *row.Host
		}
		port := 587
		if row.Port != nil {
			port = *row.Port
		}
		security := "starttls"
		if row.Security != nil && *row.Security != "" {
			security = *row.Security
		}
		helo := "localhost"
		if row.HELO != nil && *row.HELO != "" {
			helo = *row.HELO
		}
		p, err := provider.NewSMTP("smtp", provider.SMTPConfig{
			Host: host, Port: port, Username: creds.Username, Password: creds.Password, Security: security, HELO: helo,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errProviderUnusable, err)
		}
		return p, nil
	case "postmark":
		baseURL := ""
		if row.Host != nil {
			baseURL = strings.TrimSpace(*row.Host)
		}
		p, err := provider.NewPostmark(provider.PostmarkConfig{
			ServerToken: creds.ServerToken, MessageStream: creds.MessageStream, BaseURL: baseURL,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errProviderUnusable, err)
		}
		return p, nil
	case "mailgun":
		baseURL := ""
		if row.Host != nil {
			baseURL = strings.TrimSpace(*row.Host)
		}
		p, err := provider.NewMailgun(provider.MailgunConfig{
			APIKey: creds.APIKey, Domain: creds.Domain, BaseURL: baseURL,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errProviderUnusable, err)
		}
		return p, nil
	case "sesv2":
		region := ""
		if row.Region != nil {
			region = *row.Region
		}
		baseURL := ""
		if row.Host != nil {
			baseURL = strings.TrimSpace(*row.Host)
		}
		p, err := provider.NewSESv2(provider.SESv2Config{
			Region: region, AccessKeyID: creds.AccessKeyID, SecretAccessKey: creds.SecretAccessKey, BaseURL: baseURL,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errProviderUnusable, err)
		}
		return p, nil
	case "brevo":
		baseURL := ""
		if row.Host != nil {
			baseURL = strings.TrimSpace(*row.Host)
		}
		p, err := provider.NewBrevo(provider.BrevoConfig{
			APIKey: creds.APIKey, BaseURL: baseURL,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errProviderUnusable, err)
		}
		return p, nil
	case "scaleway":
		baseURL := ""
		if row.Host != nil {
			baseURL = strings.TrimSpace(*row.Host)
		}
		region := ""
		if row.Region != nil {
			region = strings.TrimSpace(*row.Region)
		}
		p, err := provider.NewScaleway(provider.ScalewayConfig{
			APIKey: creds.APIKey, ProjectID: creds.ProjectID, Region: region, BaseURL: baseURL,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errProviderUnusable, err)
		}
		return p, nil
	case "direct":
		helo := w.directHELO
		if row.HELO != nil && *row.HELO != "" {
			helo = *row.HELO
		}
		p, err := provider.NewDirect(provider.DirectConfig{HELO: helo, ProxyURL: w.directProxy, LocalAddr: w.directBind, LocalAddrs: w.directBinds})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errProviderUnusable, err)
		}
		return p, nil
	case "cloudflare":
		baseURL := ""
		if row.Host != nil {
			baseURL = strings.TrimSpace(*row.Host)
		}
		p, err := provider.NewCloudflare(provider.CloudflareConfig{
			APIToken: creds.APIToken, AccountID: creds.AccountID, BaseURL: baseURL,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errProviderUnusable, err)
		}
		return p, nil
	case "resend":
		baseURL := ""
		if row.Host != nil {
			baseURL = strings.TrimSpace(*row.Host)
		}
		p, err := provider.NewResend(provider.ResendConfig{
			APIKey: creds.APIKey, BaseURL: baseURL,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errProviderUnusable, err)
		}
		return p, nil
	case "sendgrid":
		baseURL := ""
		if row.Host != nil {
			baseURL = strings.TrimSpace(*row.Host)
		}
		p, err := provider.NewSendGrid(provider.SendGridConfig{
			APIKey: creds.APIKey, BaseURL: baseURL,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errProviderUnusable, err)
		}
		return p, nil
	case "mailjet":
		baseURL := ""
		if row.Host != nil {
			baseURL = strings.TrimSpace(*row.Host)
		}
		p, err := provider.NewMailjet(provider.MailjetConfig{
			APIKey: creds.APIKey, SecretKey: creds.SigningKey, BaseURL: baseURL,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errProviderUnusable, err)
		}
		return p, nil
	case "sparkpost":
		baseURL := ""
		if row.Host != nil {
			baseURL = strings.TrimSpace(*row.Host)
		}
		p, err := provider.NewSparkPost(provider.SparkPostConfig{
			APIKey: creds.APIKey, BaseURL: baseURL,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errProviderUnusable, err)
		}
		return p, nil
	case "gmail":
		baseURL := ""
		if row.Host != nil {
			baseURL = strings.TrimSpace(*row.Host)
		}
		p, err := provider.NewGmail(provider.GmailConfig{
			AccessToken: creds.AccessToken, User: creds.UserID, BaseURL: baseURL,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errProviderUnusable, err)
		}
		return p, nil
	case "msgraph":
		baseURL := ""
		if row.Host != nil {
			baseURL = strings.TrimSpace(*row.Host)
		}
		p, err := provider.NewMSGraph(provider.MSGraphConfig{
			AccessToken: creds.AccessToken, User: creds.UserID, BaseURL: baseURL,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errProviderUnusable, err)
		}
		return p, nil
	case "mailersend":
		baseURL := ""
		if row.Host != nil {
			baseURL = strings.TrimSpace(*row.Host)
		}
		p, err := provider.NewMailerSend(provider.MailerSendConfig{
			APIKey: creds.APIKey, BaseURL: baseURL,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errProviderUnusable, err)
		}
		return p, nil
	case "acs":
		baseURL := ""
		if row.Host != nil {
			baseURL = strings.TrimSpace(*row.Host)
		}
		p, err := provider.NewACS(provider.ACSConfig{
			AccessKey: creds.AccessKey, SenderAddress: creds.SenderAddress, BaseURL: baseURL,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errProviderUnusable, err)
		}
		return p, nil
	default:
		return nil, fmt.Errorf("%w: unknown provider type %q", errProviderUnusable, row.Type)
	}
}

// dkimSigner returns the cached parsed signer for a domain's sealed key,
// decrypting and parsing only on a cache miss. The cache key hashes the
// sealed bytes, so a rotation (or identical key re-sealed) is picked up
// immediately on the next send. A nil cache builds uncached, as before.
func (w *Worker) dkimSigner(d *store.Domain) (crypto.Signer, error) {
	if w.dkimCache == nil {
		return parseDKIMSigner(w.secretKey, d.DKIMPrivateEncrypted)
	}
	key := dkimCacheKeyFor(d.ID, d.DKIMSelector, d.DKIMPrivateEncrypted)
	return w.dkimCache.getOrParse(key, func() (crypto.Signer, error) {
		return parseDKIMSigner(w.secretKey, d.DKIMPrivateEncrypted)
	})
}

func (w *Worker) signIfDomain(ctx context.Context, e store.Email, raw []byte, resolved resolvedProvider) ([]byte, error) {
	// SES and SESv2 sign with Easy DKIM themselves and Postmark/Mailgun/Brevo sign with
	// the sender domain's DKIM configured there; herald never adds a
	// second signature for any of them.
	if strings.EqualFold(resolved.name, "ses") || strings.EqualFold(resolved.name, "postmark") || strings.EqualFold(resolved.name, "mailgun") || strings.EqualFold(resolved.name, "brevo") || strings.EqualFold(resolved.name, "scaleway") || strings.EqualFold(resolved.name, "sesv2") || strings.EqualFold(resolved.name, "cloudflare") || strings.EqualFold(resolved.name, "resend") || strings.EqualFold(resolved.name, "sendgrid") || strings.EqualFold(resolved.name, "mailjet") || strings.EqualFold(resolved.name, "sparkpost") || strings.EqualFold(resolved.name, "gmail") || strings.EqualFold(resolved.name, "msgraph") || strings.EqualFold(resolved.name, "acs") || strings.EqualFold(resolved.name, "mailersend") {
		return raw, nil
	}
	d := resolved.domain
	if d == nil {
		_, domain, err := envelopeSender(e.Sender)
		if err != nil {
			return nil, err
		}
		found, err := w.store.DomainByName(ctx, e.ProjectID, domain)
		if errors.Is(err, store.ErrNotFound) {
			return raw, nil
		}
		if err != nil {
			return nil, err
		}
		d = &found
	}
	key, err := w.dkimSigner(d)
	if err != nil {
		return nil, err
	}
	var signed bytes.Buffer
	err = dkim.Sign(&signed, bytes.NewReader(raw), &dkim.SignOptions{
		Domain: d.Name, Selector: d.DKIMSelector, Signer: key,
		HeaderCanonicalization: dkim.CanonicalizationRelaxed,
		BodyCanonicalization:   dkim.CanonicalizationRelaxed,
	})
	if err != nil {
		return nil, fmt.Errorf("dkim sign: %w", err)
	}
	return signed.Bytes(), nil
}

var retrySchedule = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}

func retryAt(attempts int) (time.Time, bool) {
	if attempts < 1 || attempts > len(retrySchedule) {
		return time.Time{}, false
	}
	return time.Now().Add(retrySchedule[attempts-1]), true
}

// send walks one claimed email to its outcome without writing any of
// it. Every decision the old per-send commit chain made — the terminal
// transition the MarkEmail* family would have written, failover and
// suppression_checked events, recipient suppressions, provider-health
// mirrors, bounce suppressions — is accumulated in the returned
// SendOutcome for the caller's batch commit (see deliverClaimed).
// Reads stay immediate: the suppression recheck still runs before every
// handoff, and the in-memory health tracker still updates the moment a
// handoff succeeds or fails, so failover and cooldown decisions inside
// this claim see exactly what they saw before. A non-nil error aborts
// before an outcome is decided (store read failure); the caller
// discards the outcome and the row stays 'sending' for lease reclaim.
func (w *Worker) send(ctx context.Context, e store.Email) (store.SendOutcome, error) {
	oc := store.SendOutcome{EmailID: e.ID, ProjectID: e.ProjectID}
	terminal := func(status, detail, response string, providerName, providerMessageID *string, next *time.Time) (store.SendOutcome, error) {
		oc.HasTerminal = true
		oc.Status = status
		oc.Detail = detail
		oc.Response = response
		oc.Provider = providerName
		oc.ProviderMessageID = providerMessageID
		oc.NextAttempt = next
		return oc, nil
	}
	failed := func(detail, response string) (store.SendOutcome, error) {
		return terminal("failed", detail, response, nil, nil, nil)
	}
	providerFailed := func(name, detail, response string) (store.SendOutcome, error) {
		return terminal("failed", detail, response, &name, nil, nil)
	}
	envelopeFrom, senderDomain, err := envelopeSender(e.Sender)
	if err != nil {
		return failed("The From address is not valid RFC 5322.", "invalid_sender")
	}
	all := append(append([]string{}, recipientAddrs(e.Recipients, "to")...), append(recipientAddrs(e.Recipients, "cc"), recipientAddrs(e.Recipients, "bcc")...)...)
	hits, err := w.store.SuppressedAddresses(ctx, e.ProjectID, all)
	if err != nil {
		return store.SendOutcome{}, err
	}
	if len(hits) > 0 {
		addrs := make([]string, 0, len(hits))
		for addr := range hits {
			addrs = append(addrs, addr)
		}
		sort.Strings(addrs)
		for _, addr := range addrs {
			oc.SuppressedRecipients = append(oc.SuppressedRecipients, store.SuppressedRecipientWrite{Address: addr, Reason: hits[addr].Reason})
		}
		kept := make([]store.Recipient, 0, len(e.Recipients))
		for _, r := range e.Recipients {
			if _, blocked := hits[r.Address]; !blocked {
				kept = append(kept, r)
			}
		}
		e.Recipients = kept
	}
	to := recipientAddrs(e.Recipients, "to")
	cc := recipientAddrs(e.Recipients, "cc")
	bcc := recipientAddrs(e.Recipients, "bcc")
	recipientCount := len(to) + len(cc) + len(bcc)
	if recipientCount == 0 {
		return terminal("suppressed", "Every recipient is on the suppression list; the provider was never called", "", nil, nil, nil)
	}
	candidates, err := w.resolveCandidates(ctx, e, senderDomain)
	if err != nil {
		return store.SendOutcome{}, err
	}
	// A fast-path claim was taken without the direct per-destination
	// caps/fairness (see ClaimEmails). If routing has since become
	// direct, hand the email back untouched — no provider call, no
	// consumed attempt — so the next, direct-aware claim applies
	// the caps instead of this claim bypassing them uncapped.
	if e.FastPathClaim {
		for _, cand := range candidates {
			if cand.name == "direct" {
				return store.SendOutcome{EmailID: e.ID, RequeueForDirect: true, ExpectedAttempts: e.Attempts}, nil
			}
		}
	}
	// Mail queued or scheduled before the operator disabled sending for this
	// domain fails permanently here instead of being handed to a provider.
	// Test-mode rows are never claimed, so they are unaffected.
	if dom := candidates[0].domain; dom != nil && !dom.Sending {
		return providerFailed(candidates[0].name, "Sending is disabled for the domain "+dom.Name+".", "domain_sending_disabled")
	}
	if w.bounceDomain != "" && recipientCount == 1 {
		recipient := ""
		for _, rcpts := range [][]string{to, cc, bcc} {
			if len(rcpts) == 1 {
				recipient = rcpts[0]
			}
		}
		envelopeFrom = bounce.Address(w.secretKey, e.ProjectID, e.ID, recipient, w.bounceDomain)
	}
	// One claim walks the candidate list in order (§4.3 failover). The
	// suppression check above ran once for this claim and still precedes
	// every handoff; its event is accumulated here and written with the
	// batch outcome, naming that candidate. Only
	// transient, non-recipient failures fail over: hard rejections are
	// the message's fault and never reach the next provider. A chain
	// holds at most MaxProviderChainLength entries, so the pass is capped.
	inChain := len(candidates) > 1
	var raw []byte
	built := false
	tracked := false
	var lastName string
	var lastErr error
	lastRetryable := false
	alreadySuppressed := map[string]bool{}
	for _, s := range oc.SuppressedRecipients {
		alreadySuppressed[s.Address] = true
	}
	for i, cand := range candidates {
		if cand.err != nil {
			lastName, lastErr, lastRetryable = cand.name, cand.err, false
			if inChain {
				oc.Events = append(oc.Events, failoverEvent(e, cand, i, "unusable", "This provider in the domain's chain is not usable; trying the next provider in the chain.", cand.err))
			}
			continue
		}
		if inChain && w.health.degraded(cand.id) {
			cause := fmt.Errorf("provider %s is degraded after consecutive transient failures", cand.id)
			lastName, lastErr, lastRetryable = cand.name, cause, true
			oc.Events = append(oc.Events, failoverEvent(e, cand, i, "skipped_cooldown", "Provider skipped: degraded after consecutive transient failures and cooling down; trying the next provider in the chain.", cause))
			continue
		}
		localAddr := ""
		if cand.name == "direct" {
			domains := directWarmupDomains(to, cc, bcc)
			ips := directWarmupIPs(w.directBinds, w.directBind)
			allowed, deferUntil, chosenIP, err := w.store.ReserveDirectWarmup(ctx, e.ProjectID, ips, domains, time.Now().UTC())
			if err != nil {
				return store.SendOutcome{}, err
			}
			if !allowed {
				return store.SendOutcome{EmailID: e.ID, RequeueForDirect: true, RequeueAt: &deferUntil, ExpectedAttempts: e.Attempts}, nil
			}
			localAddr = chosenIP
		}
		// Per-attempt suppression recheck: a recipient suppressed after
		// the pre-loop check (e.g. by a bounce on attempt 1, or an
		// operator block while attempt 1 was in flight) must never be
		// handed to the next provider in the chain.
		if i > 0 {
			remaining := append(append(append([]string{}, to...), cc...), bcc...)
			hits2, err := w.store.SuppressedAddresses(ctx, e.ProjectID, remaining)
			if err != nil {
				return store.SendOutcome{}, err
			}
			var fresh []string
			for addr := range hits2 {
				if !alreadySuppressed[addr] {
					fresh = append(fresh, addr)
				}
			}
			if len(fresh) > 0 {
				sort.Strings(fresh)
				for _, addr := range fresh {
					alreadySuppressed[addr] = true
					oc.SuppressedRecipients = append(oc.SuppressedRecipients, store.SuppressedRecipientWrite{Address: addr, Reason: hits2[addr].Reason})
				}
				kept := make([]store.Recipient, 0, len(e.Recipients))
				for _, r := range e.Recipients {
					if _, blocked := hits2[r.Address]; !blocked {
						kept = append(kept, r)
					}
				}
				e.Recipients = kept
				to = recipientAddrs(e.Recipients, "to")
				cc = recipientAddrs(e.Recipients, "cc")
				bcc = recipientAddrs(e.Recipients, "bcc")
				if len(to)+len(cc)+len(bcc) == 0 {
					if w.observer != nil {
						w.observer.ObserveProviderAttempt(cand.name, "suppressed", 0)
					}
					return terminal("suppressed", "Every recipient is on the suppression list; the next provider was never called", "", nil, nil, nil)
				}
				// Rebuild the MIME (and, below, the DKIM signature) for
				// the narrowed recipient list. A forwarded RawMIME copy
				// stays byte-for-byte; only its envelope narrows.
				if e.RawMIME == nil {
					built = false
				}
			}
		}
		suppressionData := map[string]any{
			"detail":   fmt.Sprintf("Suppression check passed before provider handoff attempt %d", e.Attempts),
			"attempt":  e.Attempts,
			"provider": cand.name,
		}
		if cand.id != "" {
			suppressionData["provider_id"] = cand.id
		}
		oc.Events = append(oc.Events, store.PendingEvent{Type: "email.suppression_checked", Data: suppressionData})
		if !built {
			// A forwarded inbound copy (RawMIME set) goes out byte for
			// byte: tracking rewrites and MIME rebuilding would both
			// break the original DKIM signature the copy relies on for
			// DMARC alignment. The envelope above is already rewritten
			// — a forwarded copy has exactly one recipient, so the
			// recipient-bound return-path rewrite applies whenever a
			// bounce domain is configured.
			if e.RawMIME != nil {
				raw = e.RawMIME
			} else {
				if !tracked {
					e = w.applyTracking(ctx, e)
					tracked = true
				}
				raw, err = provider.BuildMIME(e, to, cc)
				if err != nil {
					return failed(err.Error(), "invalid_message")
				}
			}
			built = true
		}
		// Signing is per candidate: SES signs itself, an smtp candidate
		// signs with the domain key. A signing failure is the domain's
		// fault, so it never fails over.
		signed, err := w.signIfDomain(ctx, e, raw, cand.resolvedProvider)
		if err != nil {
			return failed("The domain signing key could not be used.", "dkim_error")
		}
		sendStart := time.Now()
		providerMessageID, sendErr := cand.provider.Send(ctx, provider.Message{ID: e.ID, From: envelopeFrom, To: to, CC: cc, BCC: bcc, Raw: signed, LocalAddr: localAddr})
		if w.observer != nil {
			outcome := "permanent_error"
			if sendErr == nil {
				outcome = "sent"
			} else if provider.IsTransient(sendErr) {
				outcome = "transient_error"
			}
			w.observer.ObserveProviderAttempt(cand.name, outcome, time.Since(sendStart))
		}
		if sendErr == nil {
			w.health.recordSuccess(cand.id)
			if cand.id != "" {
				oc.Health = append(oc.Health, store.ProviderHealthWrite{ProjectID: e.ProjectID, ProviderID: cand.id, Success: true})
			}
			if providerMessageID == "" {
				providerMessageID = cand.name + ":" + e.ID
			}
			return terminal("sent", "The provider accepted the message", providerMessageID, &cand.name, &providerMessageID, nil)
		}
		lastName, lastErr = cand.name, sendErr
		if provider.IsTransient(sendErr) {
			lastRetryable = true
			if provider.RejectedRecipient(sendErr) != "" {
				// A transient recipient rejection is the recipient's
				// fault, not this provider's: it retries on the normal
				// schedule and never fails over (and never counts
				// against provider health).
				break
			}
			failures, until := w.health.recordFailure(cand.id)
			if cand.id != "" {
				oc.Health = append(oc.Health, store.ProviderHealthWrite{ProjectID: e.ProjectID, ProviderID: cand.id, ConsecutiveFailures: failures, CooldownUntil: until})
			}
			if i+1 < len(candidates) {
				oc.Events = append(oc.Events, failoverEvent(e, cand, i, "transient_failure", "This provider failed transiently; trying the next provider in the domain's chain.", sendErr))
				continue
			}
			break
		}
		lastRetryable = false
		if recipient := provider.RejectedRecipient(sendErr); recipient != "" {
			oc.Suppressions = append(oc.Suppressions, bounceSuppression(e.ProjectID, recipient, sendErr.Error()))
		}
		return providerFailed(cand.name, "The provider rejected the message.", sendErr.Error())
	}
	// No candidate delivered. A transient exhaustion (or every candidate
	// cooling down) follows the normal retry schedule named by the last
	// candidate; configuration failures with nothing usable left fail
	// permanently exactly as the single-provider path did.
	lastResponse := ""
	if lastErr != nil {
		lastResponse = lastErr.Error()
	}
	if lastRetryable {
		if next, ok := retryAt(e.Attempts); ok {
			return terminal("queued", "The provider could not be reached; herald will retry", lastResponse, &lastName, nil, &next)
		}
		return providerFailed(lastName, "The provider could not be reached after every retry.", lastResponse)
	}
	return providerFailed(lastName, "No usable outbound provider is configured for this domain.", lastResponse)
}

// bounceSuppression builds the suppression a hard recipient rejection
// earns. The batch commit inserts it with the outcome (an existing
// suppression is a no-op there, as CreateSuppression's ErrExists was
// for the old immediate call).
func bounceSuppression(projectID, recipient, response string) store.OutcomeSuppression {
	recipient = strings.ToLower(recipient)
	notes := bounceSuppressionNotes(response)
	reason := "Hard bounce reported by the provider during recipient handoff"
	return store.OutcomeSuppression{
		ProjectID: projectID, Type: "bounce", Address: &recipient,
		Reason: reason, Notes: &notes,
	}
}

func bounceSuppressionNotes(response string) string {
	fields := strings.Fields(response)
	if len(fields) >= 2 && fields[0] == "smtp" && len(fields[1]) == 3 {
		summary := "smtp " + fields[1]
		if len(fields) >= 3 && isEnhancedStatusCode(fields[2]) {
			summary += " " + fields[2]
		}
		return summary + " permanent recipient rejection"
	}
	return "provider permanent recipient rejection"
}

func isEnhancedStatusCode(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}
