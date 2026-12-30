// Package smsworker is the SMS background loop: it reclaims expired
// claims and delivers queued provider-kind messages (twilio/http) inline.
// Android messages are delivered by device poll, never here — but their
// expired claims reclaim the same way. Claims use FOR UPDATE SKIP LOCKED
// in the store, so concurrent workers are safe without an advisory lock
// (the periodic reclaim is equally claim-safe: it only moves rows whose
// lease lapsed, and a late outcome from the old claimer then matches no
// sending row).
package smsworker

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Dvorinka/herald/internal/egress"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/optintoken"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/smsprovider"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/tracking"
)

// Lease is how long a claim (device poll or provider batch) may run
// before ReclaimExpiredSMS requeues it — mirroring the email outbox's
// two-minute stale reclaim.
const Lease = 2 * time.Minute

type Worker struct {
	store         *store.Store
	secretKey     secret.Key
	secretKeyring *secret.Keyring
	log           *slog.Logger
	interval      time.Duration
	batch         int
	concurrency   int
	lease         time.Duration
	httpClient    *http.Client
	dailyCap      int
	publicURL     string
	lastUnknownAt time.Time
	// newSender builds the adapter for a row; tests inject a fake.
	newSender func(store.SMSSender, store.SMSCredentials) (smsprovider.Sender, error)
}

// Option customizes a Worker.
type Option func(*Worker)

func WithInterval(d time.Duration) Option {
	return func(w *Worker) { w.interval = d }
}

func WithLease(d time.Duration) Option {
	return func(w *Worker) { w.lease = d }
}

func WithBatchSize(n int) Option {
	return func(w *Worker) {
		if n > 0 {
			w.batch = n
		}
	}
}

// WithConcurrency bounds in-flight deliveries in one batch. n<=0
// (the default) means the whole batch runs concurrently - provider
// HTTP latency, not CPU, dominates each delivery.
func WithConcurrency(n int) Option {
	return func(w *Worker) {
		if n > 0 {
			w.concurrency = n
		}
	}
}

// WithHTTPClient overrides the provider HTTP client (test seam for
// httptest loopback servers). Without it, deliveries use a
// netguard-guarded client so a sender's base_url can never reach
// private/loopback targets unless explicitly allowlisted.
func WithHTTPClient(c *http.Client) Option {
	return func(w *Worker) { w.httpClient = c }
}

// WithKeyring enables versioned keyring decryption for rotated SMS credentials.
func WithKeyring(kr *secret.Keyring) Option {
	return func(w *Worker) { w.secretKeyring = kr }
}

// WithPublicURL sets the instance public URL used to build tracked SMS links.
func WithPublicURL(u string) Option { return func(w *Worker) { w.publicURL = u } }

// WithDailyCap bounds provider handoffs per project per UTC day; zero
// disables the cap. Messages over the cap are deferred to the next UTC day.
func WithDailyCap(n int) Option {
	return func(w *Worker) { w.dailyCap = n }
}

func New(st *store.Store, key secret.Key, log *slog.Logger, opts ...Option) *Worker {
	w := &Worker{store: st, secretKey: key, log: log, interval: time.Second, batch: 10, lease: Lease,
		httpClient: netguard.NewDefault().HTTPClient(30 * time.Second)}
	w.newSender = func(snd store.SMSSender, creds store.SMSCredentials) (smsprovider.Sender, error) {
		return smsprovider.NewForSender(snd, creds, w.httpClient)
	}
	for _, opt := range opts {
		opt(w)
	}
	return w
}

func (w *Worker) Run(ctx context.Context) {
	for {
		for {
			processed, err := w.ProcessOnce(ctx)
			if err != nil && ctx.Err() == nil {
				w.log.ErrorContext(ctx, "sms worker pass", "error", err)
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

// ProcessOnce reclaims expired claims, then delivers one provider
// batch concurrently (bounded by WithConcurrency, default the whole
// batch): one slow provider response must not stall the rest of the
// claimed batch. Per-message failures are logged, never fatal - an
// outcome record failure retries on the next claim after lease lapse.
func (w *Worker) ProcessOnce(ctx context.Context) (bool, error) {
	// Reconciliation: messages still sent after 12h get one delivery_unknown
	// event (Twilio's documented best practice); checked at most every 10m.
	if w.lastUnknownAt.IsZero() || time.Since(w.lastUnknownAt) >= 10*time.Minute {
		if n, err := w.store.MarkStaleSMSDeliveryUnknown(ctx, 12*time.Hour); err != nil {
			w.log.ErrorContext(ctx, "sms delivery-unknown reconciliation", "error", err)
		} else if n > 0 {
			w.log.InfoContext(ctx, "sms delivery unknown recorded", "count", n)
		}
		w.lastUnknownAt = time.Now()
	}
	if _, err := w.store.ReclaimExpiredSMS(ctx, w.lease); err != nil {
		return false, err
	}
	promoted, err := w.store.PromoteDueScheduledSMS(ctx)
	if err != nil {
		return false, err
	}
	broadcasts, err := w.store.QueueDueSMSBroadcasts(ctx)
	if err != nil {
		return false, err
	}
	msgs, err := w.store.ClaimSMSProviderBatch(ctx, w.batch)
	if err != nil {
		return false, err
	}
	// Reserve today's handoff budget per project before any concurrent
	// delivery starts; rows over the cap are deferred to the next UTC day.
	deliverable := make([]store.SMSMessage, 0, len(msgs))
	if w.dailyCap > 0 {
		dayStart := time.Now().UTC().Truncate(24 * time.Hour)
		budget := map[string]int{}
		for _, m := range msgs {
			left, ok := budget[m.ProjectID]
			if !ok {
				sent, err := w.store.CountSMSHandedOffSince(ctx, m.ProjectID, dayStart)
				if err != nil {
					return false, err
				}
				left = max(w.dailyCap-sent, 0)
			}
			if left == 0 {
				if err := w.store.DeferSMS(ctx, m.ID, dayStart.Add(24*time.Hour)); err != nil {
					w.log.ErrorContext(ctx, "defer sms over daily cap", "error", err, "message_id", m.ID)
				}
				continue
			}
			budget[m.ProjectID] = left - 1
			deliverable = append(deliverable, m)
		}
	} else {
		deliverable = append(deliverable, msgs...)
	}
	n := w.concurrency
	if n <= 0 || n > len(deliverable) {
		n = len(deliverable)
	}
	sem := make(chan struct{}, max(n, 1))
	var wg sync.WaitGroup
	for _, m := range deliverable {
		wg.Add(1)
		go func(m store.SMSMessage) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if err := w.deliver(ctx, m); err != nil {
				w.log.ErrorContext(ctx, "sms deliver", "error", err, "message_id", m.ID)
			}
		}(m)
	}
	wg.Wait()
	return len(msgs) > 0 || promoted > 0 || broadcasts > 0, nil
}

// trackedBody wraps http(s) URLs in the outgoing SMS body through the click
// redirect when the project opted into click tracking. The stored body keeps
// the sender's original text; retries re-derive the same token.
func (w *Worker) trackedBody(ctx context.Context, m store.SMSMessage) string {
	ts, err := w.store.TrackingSettings(ctx, m.ProjectID)
	if err != nil || !ts.Click {
		return m.Body
	}
	base := tracking.Base(ts, w.publicURL)
	if base == "" {
		return m.Body
	}
	publicBase := strings.TrimRight(w.publicURL, "/")
	key := tracking.SigningKey(w.secretKeyring, w.secretKey)
	keyBytes := key[:]
	return tracking.RewriteTextURLs(m.Body, func(raw string) string {
		if tracking.SkipURL(raw, base, publicBase) {
			return raw
		}
		linkID := ""
		if link, err := w.store.EnsureTrackingLink(ctx, m.ProjectID, "sms_message", m.ID, "sms", raw, ""); err == nil {
			linkID = link.ID
		}
		tok := optintoken.Mint(keyBytes, 180*24*time.Hour, optintoken.Claims{
			Purpose: optintoken.PurposeClick, ProjectID: m.ProjectID, MessageID: m.ID,
			URL: raw, LinkID: linkID, Channel: "sms",
		})
		return base + "/t/c/" + tok
	})
}

func (w *Worker) deliver(ctx context.Context, m store.SMSMessage) error {
	ctx = egress.WithScope(ctx, m.ProjectID)
	// Suppression re-check before every provider handoff (always).
	hits, err := w.store.SuppressedAddressesForChannel(ctx, m.ProjectID, "sms", []string{m.ToNumber})
	if err != nil {
		return err
	}
	// Only a type='sms' row blocks SMS; other-channel rows for the same
	// E.164 number (voice DNC) do not apply here.
	if sup, ok := hits[m.ToNumber]; ok && sup.Type == "sms" {
		return w.store.MarkSMSSuppressed(ctx, m.ID)
	}
	if m.SenderID == nil {
		return errors.New("sms message has no sender")
	}
	snd, err := w.store.GetSMSSender(ctx, m.ProjectID, *m.SenderID)
	if err != nil {
		return err
	}
	if !snd.Enabled || snd.Kind == "android" {
		// Disabled after assignment: put it back with a backoff-shaped
		// outcome the caller can see — recorded as transient so it
		// retries (and eventually fails) rather than vanishing.
		return w.store.RecordSMSOutcome(ctx, store.SMSOutcome{
			MessageID: m.ID, Transient: true, ErrorDetail: "sms sender is disabled",
		})
	}
	if quiet, until := snd.QuietUntil(time.Now()); quiet {
		return w.store.DeferSMS(ctx, m.ID, until)
	}
	plain, err := secret.OpenWith(w.secretKeyring, w.secretKey, snd.CredentialsEncrypted)
	if err != nil {
		return w.store.RecordSMSOutcome(ctx, store.SMSOutcome{
			MessageID: m.ID, Permanent: true, ErrorDetail: "sms sender credentials cannot be read",
		})
	}
	creds, err := store.UnmarshalSMSCredentials(plain)
	if err != nil {
		return w.store.RecordSMSOutcome(ctx, store.SMSOutcome{
			MessageID: m.ID, Permanent: true, ErrorDetail: "sms sender credentials are invalid",
		})
	}
	adapter, err := w.newSender(snd, creds)
	if err != nil {
		return w.store.RecordSMSOutcome(ctx, store.SMSOutcome{
			MessageID: m.ID, Permanent: true, ErrorDetail: err.Error(),
		})
	}
	from := ""
	if snd.FromNumber != nil {
		from = *snd.FromNumber
	}
	providerID, serr := adapter.Send(ctx, smsprovider.Message{ID: m.ID, To: m.ToNumber, From: from, Body: w.trackedBody(ctx, m), MediaURLs: m.MediaURLs})
	if serr == nil {
		return w.store.RecordSMSOutcome(ctx, store.SMSOutcome{MessageID: m.ID, Sent: true, ProviderMessageID: providerID})
	}
	oc := store.SMSOutcome{MessageID: m.ID, ErrorDetail: serr.Error()}
	switch {
	case smsprovider.IsTransient(serr):
		oc.Transient = true
	case smsprovider.IsPermanent(serr):
		oc.Permanent = true
		oc.Suppress = smsprovider.RejectedRecipient(serr) != ""
	default:
		oc.Transient = true
	}
	return w.store.RecordSMSOutcome(ctx, oc)
}
