// Package outbox drains queued email rows. Rows are the queue: claiming,
// retrying and delivery state all happen in Postgres.
package outbox

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/Dvorinka/herald/internal/bounce"
	"github.com/Dvorinka/herald/internal/egress"
	"github.com/Dvorinka/herald/internal/netguard"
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
	secretKeyring *secret.Keyring
	httpClient    *http.Client
	guard         *netguard.Guard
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

// WithKeyring enables versioned keyring decryption for rotated provider and DKIM secrets.
func WithKeyring(kr *secret.Keyring) WorkerOption {
	return func(w *Worker) { w.secretKeyring = kr }
}

// WithHTTPClient sets the netguard-guarded HTTP client used for DB-configured HTTP providers.
func WithHTTPClient(c *http.Client) WorkerOption {
	return func(w *Worker) {
		if c != nil {
			w.httpClient = c
		}
	}
}

// WithGuard sets the netguard egress guard used for DB-configured SMTP and direct providers.
func WithGuard(g *netguard.Guard) WorkerOption {
	return func(w *Worker) {
		if g != nil {
			w.guard = g
		}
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
	ctx = egress.WithScope(ctx, e.ProjectID)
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
			"detail":     fmt.Sprintf("Suppression check passed before provider handoff attempt %d", e.Attempts),
			"attempt":    e.Attempts,
			"provider":   cand.name,
			"message_id": e.MessageID,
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
