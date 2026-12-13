// Package outbox drains queued email rows. Rows are the queue: claiming,
// retrying and delivery state all happen in Postgres.
package outbox

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-msgauth/dkim"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/Dvorinka/herald/internal/bounce"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

type Worker struct {
	store        *store.Store
	provider     provider.Provider
	log          *slog.Logger
	secretKey    secret.Key
	bounceDomain string
	publicURL    string
	directHELO   string
	interval     time.Duration
	health       *providerHealth
	tracer       trace.Tracer
	concurrency  int
}

// defaultDeliveryConcurrency bounds how many claimed emails one worker
// delivers at the same time. One claim loop used to walk the whole
// per-message commit chain (claim, suppression recheck, handoff,
// mark-sent) strictly sequentially, so a single worker sustained only
// ~46-64 sends/s on a 16-core host: the chain is database-commit-bound,
// not provider-bound (docs/load-testing.md). Delivering a claimed batch
// concurrently overlaps those commits and handoffs without changing any
// per-email transaction boundary. Eight matches the loop count that
// cleared 100/s in the load harness while staying conservative for the
// 2 vCPU reference host; like DirectPerDestinationConcurrency it is a
// named constant with no env override.
const defaultDeliveryConcurrency = 8

// WorkerOption customizes a Worker at construction.
type WorkerOption func(*Worker)

// WithDirectHELO sets the fallback EHLO name for direct-delivery
// provider rows that carry no HELO of their own (the row's helo wins).
func WithDirectHELO(helo string) WorkerOption {
	return func(w *Worker) { w.directHELO = helo }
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
	w := &Worker{store: st, provider: p, log: log, secretKey: secretKey, bounceDomain: bounceDomain, publicURL: publicURL, interval: time.Second, health: newProviderHealth(), tracer: trace.NewNoopTracerProvider().Tracer("herald/outbox"), concurrency: defaultDeliveryConcurrency}
	for _, opt := range opts {
		opt(w)
	}
	return w
}

func (w *Worker) Run(ctx context.Context) {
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
// provider resolution and handoff, exactly as the sequential worker
// always has: send records each attempt, event and status in its own
// transactions, so concurrent delivery changes no durability boundary.
func (w *Worker) deliverClaimed(ctx context.Context, e store.Email, label string) error {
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
	if err := w.send(ctx, e); err != nil {
		span.SetStatus(codes.Error, err.Error())
		span.RecordError(err)
		return err
	}
	return nil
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
	if err := w.deliverClaimed(ctx, e, label); err != nil {
		return true, err
	}
	return true, nil
}

// ProcessOnce claims due emails and delivers them concurrently,
// reporting whether any email was claimed. At most the worker's
// delivery concurrency are ever in flight: this goroutine claims the
// next email only when a delivery slot is free, handing each claim to
// a goroutine immediately, so claims (sequential, one committed
// ClaimEmail at a time) overlap in-flight deliveries. Sequential
// claims keep the store's ordering (transactional before broadcast,
// FIFO within a class) and the direct per-destination cap evaluated
// against every earlier claim exactly as under sequential delivery; a
// claimed email's own failover chain is still walked in order inside
// its goroutine, and the suppression check still precedes every
// handoff. The pass ends when a claim finds nothing due, as the
// sequential loop's did. Cancelling ctx stops further claims
// (including a claim waiting for a free slot); emails claimed but not
// yet handed off stay in 'sending' and become claimable again through
// the existing two-minute lease reclaim in ClaimEmail, unchanged. With
// concurrency 1 this is processOne.
func (w *Worker) ProcessOnce(ctx context.Context) (bool, error) {
	if w.concurrency <= 1 {
		return w.processOne(ctx)
	}
	label := w.claimLabel()
	slots := make(chan struct{}, w.concurrency)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error
	claimedAny := false
claimLoop:
	for {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			break claimLoop
		}
		e, claimed, err := w.store.ClaimEmail(ctx, label)
		if err != nil {
			<-slots
			mu.Lock()
			errs = append(errs, err)
			mu.Unlock()
			break
		}
		if !claimed {
			<-slots
			break
		}
		claimedAny = true
		wg.Add(1)
		go func(e store.Email) {
			defer wg.Done()
			defer func() { <-slots }()
			if err := w.deliverClaimed(ctx, e, label); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		}(e)
	}
	wg.Wait()
	return claimedAny, errors.Join(errs...)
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

// recordFailover writes one chain-attempt event to the email timeline:
// why this candidate did not (or will not) deliver, and what happens
// next. The winning candidate is named by the email.sent event itself.
func (w *Worker) recordFailover(ctx context.Context, e store.Email, cand providerCandidate, position int, outcome, detail string, cause error) error {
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
	if _, err := w.store.RecordEvent(ctx, e.ProjectID, "email.failover", "email", e.ID, data); err != nil {
		return fmt.Errorf("record failover: %w", err)
	}
	return nil
}

func (w *Worker) buildProvider(row store.Provider) (provider.Provider, error) {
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
		p, err := provider.NewDirect(provider.DirectConfig{HELO: helo})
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
	default:
		return nil, fmt.Errorf("%w: unknown provider type %q", errProviderUnusable, row.Type)
	}
}

func (w *Worker) signIfDomain(ctx context.Context, e store.Email, raw []byte, resolved resolvedProvider) ([]byte, error) {
	// SES and SESv2 sign with Easy DKIM themselves and Postmark/Mailgun/Brevo sign with
	// the sender domain's DKIM configured there; herald never adds a
	// second signature for any of them.
	if strings.EqualFold(resolved.name, "ses") || strings.EqualFold(resolved.name, "postmark") || strings.EqualFold(resolved.name, "mailgun") || strings.EqualFold(resolved.name, "brevo") || strings.EqualFold(resolved.name, "scaleway") || strings.EqualFold(resolved.name, "sesv2") || strings.EqualFold(resolved.name, "cloudflare") || strings.EqualFold(resolved.name, "resend") || strings.EqualFold(resolved.name, "sendgrid") || strings.EqualFold(resolved.name, "mailjet") || strings.EqualFold(resolved.name, "sparkpost") {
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
	keyPEM, err := secret.Open(w.secretKey, d.DKIMPrivateEncrypted)
	if err != nil {
		return nil, fmt.Errorf("open dkim key: %w", err)
	}
	block, _ := pem.Decode(keyPEM)
	if block == nil {
		return nil, fmt.Errorf("dkim key is not PEM")
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse dkim key: %w", err)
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

func (w *Worker) send(ctx context.Context, e store.Email) error {
	envelopeFrom, senderDomain, err := envelopeSender(e.Sender)
	if err != nil {
		return w.store.MarkEmailFailed(ctx, e.ID, "The From address is not valid RFC 5322.", "invalid_sender")
	}
	all := append(append([]string{}, recipientAddrs(e.Recipients, "to")...), append(recipientAddrs(e.Recipients, "cc"), recipientAddrs(e.Recipients, "bcc")...)...)
	hits, err := w.store.SuppressedAddresses(ctx, e.ProjectID, all)
	if err != nil {
		return err
	}
	if len(hits) > 0 {
		if err := w.store.SuppressRecipients(ctx, e.ID, hits); err != nil {
			return err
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
		return w.store.MarkEmailSuppressed(ctx, e.ID, "Every recipient is on the suppression list; the provider was never called")
	}
	candidates, err := w.resolveCandidates(ctx, e, senderDomain)
	if err != nil {
		return err
	}
	// Mail queued or scheduled before the operator disabled sending for this
	// domain fails permanently here instead of being handed to a provider.
	// Test-mode rows are never claimed, so they are unaffected.
	if dom := candidates[0].domain; dom != nil && !dom.Sending {
		return w.store.MarkEmailProviderFailed(ctx, e.ID, candidates[0].name, "Sending is disabled for the domain "+dom.Name+".", "domain_sending_disabled")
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
	// suppression check above ran once for this claim; its event is
	// recorded before every actual handoff, naming that candidate. Only
	// transient, non-recipient failures fail over: hard rejections are
	// the message's fault and never reach the next provider. A chain
	// holds at most MaxProviderChainLength entries, so the pass is capped.
	inChain := len(candidates) > 1
	var raw []byte
	built := false
	var lastName string
	var lastErr error
	lastRetryable := false
	for i, cand := range candidates {
		if cand.err != nil {
			lastName, lastErr, lastRetryable = cand.name, cand.err, false
			if inChain {
				if err := w.recordFailover(ctx, e, cand, i, "unusable", "This provider in the domain's chain is not usable; trying the next provider in the chain.", cand.err); err != nil {
					return err
				}
			}
			continue
		}
		if inChain && w.health.degraded(cand.id) {
			cause := fmt.Errorf("provider %s is degraded after consecutive transient failures", cand.id)
			lastName, lastErr, lastRetryable = cand.name, cause, true
			if err := w.recordFailover(ctx, e, cand, i, "skipped_cooldown", "Provider skipped: degraded after consecutive transient failures and cooling down; trying the next provider in the chain.", cause); err != nil {
				return err
			}
			continue
		}
		suppressionData := map[string]any{
			"detail":   fmt.Sprintf("Suppression check passed before provider handoff attempt %d", e.Attempts),
			"attempt":  e.Attempts,
			"provider": cand.name,
		}
		if cand.id != "" {
			suppressionData["provider_id"] = cand.id
		}
		if _, err := w.store.RecordEvent(ctx, e.ProjectID, "email.suppression_checked", "email", e.ID, suppressionData); err != nil {
			return fmt.Errorf("record suppression check: %w", err)
		}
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
				e = w.applyTracking(ctx, e)
				raw, err = provider.BuildMIME(e, to, cc)
				if err != nil {
					return w.store.MarkEmailFailed(ctx, e.ID, err.Error(), "invalid_message")
				}
			}
			built = true
		}
		// Signing is per candidate: SES signs itself, an smtp candidate
		// signs with the domain key. A signing failure is the domain's
		// fault, so it never fails over.
		signed, err := w.signIfDomain(ctx, e, raw, cand.resolvedProvider)
		if err != nil {
			return w.store.MarkEmailFailed(ctx, e.ID, "The domain signing key could not be used.", "dkim_error")
		}
		providerMessageID, sendErr := cand.provider.Send(ctx, provider.Message{ID: e.ID, From: envelopeFrom, To: to, CC: cc, BCC: bcc, Raw: signed})
		if sendErr == nil {
			w.health.recordSuccess(cand.id)
			if cand.id != "" {
				if err := w.store.RecordProviderSuccess(ctx, e.ProjectID, cand.id); err != nil {
					w.log.ErrorContext(ctx, "record provider health success", "provider_id", cand.id, "error", err)
				}
			}
			if providerMessageID == "" {
				providerMessageID = cand.name + ":" + e.ID
			}
			return w.store.MarkEmailSent(ctx, e.ID, cand.name, providerMessageID, providerMessageID)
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
				if err := w.store.RecordProviderFailure(ctx, e.ProjectID, cand.id, failures, until); err != nil {
					w.log.ErrorContext(ctx, "record provider health failure", "provider_id", cand.id, "error", err)
				}
			}
			if i+1 < len(candidates) {
				if err := w.recordFailover(ctx, e, cand, i, "transient_failure", "This provider failed transiently; trying the next provider in the domain's chain.", sendErr); err != nil {
					return err
				}
				continue
			}
			break
		}
		lastRetryable = false
		if recipient := provider.RejectedRecipient(sendErr); recipient != "" {
			if err := w.autoSuppressBounce(ctx, e.ProjectID, recipient, sendErr.Error()); err != nil {
				w.log.ErrorContext(ctx, "create bounce suppression", "email_id", e.ID, "error", err)
			}
		}
		return w.store.MarkEmailProviderFailed(ctx, e.ID, cand.name, "The provider rejected the message.", sendErr.Error())
	}
	// No candidate delivered. A transient exhaustion (or every candidate
	// cooling down) follows the normal retry schedule named by the last
	// candidate; configuration failures with nothing usable left fail
	// permanently exactly as the single-provider path did.
	if lastRetryable {
		if next, ok := retryAt(e.Attempts); ok {
			return w.store.MarkEmailRetry(ctx, e.ID, lastName, lastErr.Error(), next)
		}
		return w.store.MarkEmailProviderFailed(ctx, e.ID, lastName, "The provider could not be reached after every retry.", lastErr.Error())
	}
	return w.store.MarkEmailProviderFailed(ctx, e.ID, lastName, "No usable outbound provider is configured for this domain.", lastErr.Error())
}

func (w *Worker) autoSuppressBounce(ctx context.Context, projectID, recipient, response string) error {
	recipient = strings.ToLower(recipient)
	notes := bounceSuppressionNotes(response)
	_, err := w.store.CreateSuppression(ctx, projectID, "bounce", &recipient, nil, "Hard bounce reported by the provider during recipient handoff", &notes)
	if errors.Is(err, store.ErrExists) {
		return nil
	}
	return err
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
