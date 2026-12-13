// Package pushworker is the push background loop: it reclaims expired
// claims and delivers queued messages to their subscription's push
// service via the WebPush sender. Claims use FOR UPDATE SKIP LOCKED in
// the store, so concurrent workers are safe.
package pushworker

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/Dvorinka/herald/internal/pushprovider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

const Lease = 2 * time.Minute

type Worker struct {
	store       *store.Store
	secretKey   secret.Key
	log         *slog.Logger
	interval    time.Duration
	batch       int
	concurrency int
	lease       time.Duration
	httpClient  *http.Client
	vapid       pushprovider.Config
	// newSender builds the sender; tests inject a fake client via WithHTTPClient or a fake sender.
	newSender func() (pushprovider.Sender, error)
}

type Option func(*Worker)

func WithInterval(d time.Duration) Option { return func(w *Worker) { w.interval = d } }
func WithLease(d time.Duration) Option    { return func(w *Worker) { w.lease = d } }
func WithBatchSize(n int) Option {
	return func(w *Worker) {
		if n > 0 {
			w.batch = n
		}
	}
}

// WithConcurrency bounds in-flight deliveries in one batch. n<=0
// (the default) means the whole batch runs concurrently.
func WithConcurrency(n int) Option {
	return func(w *Worker) {
		if n > 0 {
			w.concurrency = n
		}
	}
}
func WithHTTPClient(c *http.Client) Option { return func(w *Worker) { w.httpClient = c } }
func WithSender(s pushprovider.Sender) Option {
	return func(w *Worker) { w.newSender = func() (pushprovider.Sender, error) { return s, nil } }
}

func New(st *store.Store, key secret.Key, vapid pushprovider.Config, log *slog.Logger, opts ...Option) *Worker {
	w := &Worker{store: st, secretKey: key, vapid: vapid, log: log, interval: time.Second, batch: 10, lease: Lease}
	w.newSender = func() (pushprovider.Sender, error) {
		return pushprovider.NewWebPushSender(w.vapid, w.httpClient)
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
				w.log.ErrorContext(ctx, "push worker pass", "error", err)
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

func (w *Worker) ProcessOnce(ctx context.Context) (bool, error) {
	if _, err := w.store.ReclaimExpiredPush(ctx, w.lease); err != nil {
		return false, err
	}
	msgs, err := w.store.ClaimPushBatch(ctx, w.batch)
	if err != nil {
		return false, err
	}
	n := w.concurrency
	if n <= 0 || n > len(msgs) {
		n = len(msgs)
	}
	sem := make(chan struct{}, max(n, 1))
	var wg sync.WaitGroup
	for _, m := range msgs {
		wg.Add(1)
		go func(m store.PushMessage) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if err := w.deliver(ctx, m); err != nil {
				w.log.ErrorContext(ctx, "push deliver", "error", err, "message_id", m.ID)
			}
		}(m)
	}
	wg.Wait()
	return len(msgs) > 0, nil
}

func (w *Worker) deliver(ctx context.Context, m store.PushMessage) error {
	if m.SubscriptionID == nil {
		return w.store.RecordPushOutcome(ctx, store.PushOutcome{MessageID: m.ID, Permanent: true, ErrorDetail: "push message has no subscription"})
	}
	sub, err := w.store.GetPushSubscription(ctx, m.ProjectID, *m.SubscriptionID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return w.store.RecordPushOutcome(ctx, store.PushOutcome{MessageID: m.ID, Permanent: true, ErrorDetail: "push subscription no longer exists"})
		}
		return err
	}
	if sub.Status != "active" {
		return w.store.RecordPushOutcome(ctx, store.PushOutcome{MessageID: m.ID, Permanent: true, Gone: true, ErrorDetail: "push subscription is gone"})
	}
	plain, err := secret.Open(w.secretKey, sub.KeysEncrypted)
	if err != nil {
		return w.store.RecordPushOutcome(ctx, store.PushOutcome{MessageID: m.ID, Permanent: true, ErrorDetail: "push subscription keys cannot be read"})
	}
	keys, err := store.UnmarshalPushKeys(plain)
	if err != nil {
		return w.store.RecordPushOutcome(ctx, store.PushOutcome{MessageID: m.ID, Permanent: true, ErrorDetail: "push subscription keys are invalid"})
	}
	decoded, err := pushprovider.ValidateSubscriptionKeys(keys.P256DH, keys.Auth)
	if err != nil {
		return w.store.RecordPushOutcome(ctx, store.PushOutcome{MessageID: m.ID, Permanent: true, ErrorDetail: err.Error()})
	}
	decoded.Endpoint = sub.Endpoint
	sender, err := w.newSender()
	if err != nil {
		detail := err.Error()
		if errors.Is(err, pushprovider.ErrNotConfigured) {
			detail = "push is not configured on this instance (HERALD_VAPID_PUBLIC_KEY/HERALD_VAPID_PRIVATE_KEY)"
		}
		return w.store.RecordPushOutcome(ctx, store.PushOutcome{MessageID: m.ID, Permanent: true, ErrorDetail: detail})
	}
	payload, _ := json.Marshal(map[string]any{
		"title": m.Title, "body": m.Body, "url": strOrEmpty(m.URL), "message_id": m.ID,
	})
	providerID, serr := sender.Send(ctx, decoded, payload)
	if serr == nil {
		return w.store.RecordPushOutcome(ctx, store.PushOutcome{MessageID: m.ID, Sent: true, ProviderMessageID: providerID})
	}
	oc := store.PushOutcome{MessageID: m.ID, ErrorDetail: serr.Error()}
	switch {
	case pushprovider.IsGone(serr):
		oc.Gone = true
		oc.Permanent = true
	case pushprovider.IsTransient(serr):
		oc.Transient = true
	case pushprovider.IsPermanent(serr):
		oc.Permanent = true
	default:
		oc.Transient = true
	}
	return w.store.RecordPushOutcome(ctx, oc)
}

func strOrEmpty(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
