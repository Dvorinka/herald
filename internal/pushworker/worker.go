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
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Dvorinka/herald/internal/egress"
	"github.com/Dvorinka/herald/internal/optintoken"
	"github.com/Dvorinka/herald/internal/pushprovider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/tracking"
)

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
	vapid         pushprovider.Config
	publicURL     string
	// newSender builds the WebPush sender; tests inject a fake client via WithHTTPClient or a fake sender.
	newSender func() (pushprovider.Sender, error)
	// Endpoint overrides for FCM/APNs adapters (tests point these at
	// httptest servers; production derives the real hosts).
	fcmSendURL  string
	fcmTokenURL string
	apnsBaseURL string

	mu sync.Mutex
	// Per-sender adapter caches keep the FCM OAuth token / APNs JWT
	// alive across messages, keyed by sender id + updated_at so a
	// credential rotation rebuilds the adapter.
	fcmCache  map[string]*pushprovider.FCMSender
	apnsCache map[string]*pushprovider.APNSSender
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

// WithKeyring enables versioned keyring decryption for rotated push credentials.
func WithKeyring(kr *secret.Keyring) Option { return func(w *Worker) { w.secretKeyring = kr } }

func WithHTTPClient(c *http.Client) Option { return func(w *Worker) { w.httpClient = c } }

// WithPublicURL sets the instance public URL used to build tracked push links.
func WithPublicURL(u string) Option { return func(w *Worker) { w.publicURL = u } }

// WithFCMEndpoints overrides the FCM send URL and OAuth token URL
// (tests). Empty keeps the production defaults (token_uri from the
// sender's sealed credentials still applies when set).
func WithFCMEndpoints(sendURL, tokenURL string) Option {
	return func(w *Worker) { w.fcmSendURL = sendURL; w.fcmTokenURL = tokenURL }
}

// WithAPNSEndpoint overrides the APNs API base URL (tests).
func WithAPNSEndpoint(baseURL string) Option { return func(w *Worker) { w.apnsBaseURL = baseURL } }
func WithSender(s pushprovider.Sender) Option {
	return func(w *Worker) { w.newSender = func() (pushprovider.Sender, error) { return s, nil } }
}

func New(st *store.Store, key secret.Key, vapid pushprovider.Config, log *slog.Logger, opts ...Option) *Worker {
	w := &Worker{store: st, secretKey: key, vapid: vapid, log: log, interval: time.Second, batch: 10, lease: Lease,
		fcmCache: map[string]*pushprovider.FCMSender{}, apnsCache: map[string]*pushprovider.APNSSender{}}
	w.newSender = func() (pushprovider.Sender, error) {
		return pushprovider.NewWebPushSender(w.vapid, w.httpClient)
	}
	for _, opt := range opts {
		opt(w)
	}
	if w.httpClient == nil {
		w.httpClient = &http.Client{
			Timeout:       15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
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

// trackedURL wraps the notification's target URL through the click redirect
// when the project opted into click tracking. Relative paths are resolved
// against HERALD_PUBLIC_URL first.
func (w *Worker) trackedURL(ctx context.Context, m store.PushMessage) string {
	raw := strOrEmpty(m.URL)
	if raw == "" {
		return ""
	}
	ts, err := w.store.TrackingSettings(ctx, m.ProjectID)
	if err != nil || !ts.Click {
		return raw
	}
	base := tracking.Base(ts, w.publicURL)
	if base == "" {
		return raw
	}
	publicBase := strings.TrimRight(w.publicURL, "/")
	target := raw
	if strings.HasPrefix(raw, "/") && publicBase != "" {
		target = publicBase + raw
	}
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return raw
	}
	if tracking.SkipURL(target, base, publicBase) {
		return target
	}
	key := tracking.SigningKey(w.secretKeyring, w.secretKey)
	keyBytes := key[:]
	linkID := ""
	if link, err := w.store.EnsureTrackingLink(ctx, m.ProjectID, "push_message", m.ID, "push", target, ""); err == nil {
		linkID = link.ID
	}
	tok := optintoken.Mint(keyBytes, 180*24*time.Hour, optintoken.Claims{
		Purpose: optintoken.PurposeClick, ProjectID: m.ProjectID, MessageID: m.ID,
		URL: target, LinkID: linkID, Channel: "push",
	})
	return base + "/t/c/" + tok
}

func (w *Worker) deliver(ctx context.Context, m store.PushMessage) error {
	if tracked := w.trackedURL(ctx, m); tracked != "" {
		u := tracked
		m.URL = &u
	}
	ctx = egress.WithScope(ctx, m.ProjectID)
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
	// Route by sender: a bound FCM/APNs sender (message sender wins,
	// then the subscription's) delivers natively; NULL keeps the
	// instance WebPush path below.
	senderID := m.SenderID
	if senderID == nil {
		senderID = sub.SenderID
	}
	if senderID != nil {
		return w.deliverDevice(ctx, m, sub, *senderID)
	}
	plain, err := secret.OpenWith(w.secretKeyring, w.secretKey, sub.KeysEncrypted)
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

// deliverDevice sends one message through its bound FCM/APNs sender:
// sealed credentials are unsealed at send time (like the SMS worker)
// and the adapter is cached per sender so OAuth/JWT tokens persist.
func (w *Worker) deliverDevice(ctx context.Context, m store.PushMessage, sub store.PushSubscription, senderID string) error {
	snd, err := w.store.GetPushSender(ctx, m.ProjectID, senderID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return w.store.RecordPushOutcome(ctx, store.PushOutcome{MessageID: m.ID, Permanent: true, ErrorDetail: "push sender no longer exists"})
		}
		return err
	}
	if !snd.Enabled {
		return w.store.RecordPushOutcome(ctx, store.PushOutcome{MessageID: m.ID, Permanent: true, ErrorDetail: "push sender is disabled"})
	}
	creds, err := w.openCreds(snd)
	if err != nil {
		return w.store.RecordPushOutcome(ctx, store.PushOutcome{MessageID: m.ID, Permanent: true, ErrorDetail: "push sender credentials cannot be read"})
	}
	cfg := store.ParsePushSenderConfig(snd.ConfigJSON)
	var providerID string
	switch snd.Kind {
	case "fcm":
		s, err := w.fcmSender(snd, cfg, creds)
		if err != nil {
			return w.store.RecordPushOutcome(ctx, store.PushOutcome{MessageID: m.ID, Permanent: true, ErrorDetail: err.Error()})
		}
		providerID, err = s.Send(ctx, pushprovider.FCMMessage{
			Token: sub.Endpoint, Title: m.Title, Body: m.Body, URL: strOrEmpty(m.URL), MessageID: m.ID,
		})
		return w.recordDeviceOutcome(ctx, m, providerID, err)
	case "apns":
		s, err := w.apnsSender(snd, cfg, creds)
		if err != nil {
			return w.store.RecordPushOutcome(ctx, store.PushOutcome{MessageID: m.ID, Permanent: true, ErrorDetail: err.Error()})
		}
		providerID, err = s.Send(ctx, pushprovider.APNSMessage{
			Token: sub.Endpoint, Title: m.Title, Body: m.Body, URL: strOrEmpty(m.URL), MessageID: m.ID,
		})
		return w.recordDeviceOutcome(ctx, m, providerID, err)
	case "ntfy":
		s, err := pushprovider.NewNtfySender(pushprovider.NtfyConfig{
			ServerURL: cfg.ServerURL, Topic: cfg.Topic,
			Token: creds.Token, Username: creds.Username, Password: creds.Password,
			HTTPClient: w.httpClient,
		})
		if err != nil {
			return w.store.RecordPushOutcome(ctx, store.PushOutcome{MessageID: m.ID, Permanent: true, ErrorDetail: err.Error()})
		}
		// The subscription endpoint is the ntfy topic.
		providerID, err = s.Send(ctx, pushprovider.Message{
			Title: m.Title, Body: m.Body, URL: strOrEmpty(m.URL), MessageID: m.ID, Topic: sub.Endpoint,
		})
		return w.recordDeviceOutcome(ctx, m, providerID, err)
	case "gotify":
		s, err := pushprovider.NewGotifySender(pushprovider.GotifyConfig{
			ServerURL: cfg.ServerURL, Token: creds.Token, HTTPClient: w.httpClient,
		})
		if err != nil {
			return w.store.RecordPushOutcome(ctx, store.PushOutcome{MessageID: m.ID, Permanent: true, ErrorDetail: err.Error()})
		}
		providerID, err = s.Send(ctx, pushprovider.Message{
			Title: m.Title, Body: m.Body, URL: strOrEmpty(m.URL), MessageID: m.ID,
		})
		return w.recordDeviceOutcome(ctx, m, providerID, err)
	default:
		return w.store.RecordPushOutcome(ctx, store.PushOutcome{MessageID: m.ID, Permanent: true, ErrorDetail: "unknown push sender kind"})
	}
}

func (w *Worker) recordDeviceOutcome(ctx context.Context, m store.PushMessage, providerID string, serr error) error {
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

func (w *Worker) openCreds(snd store.PushSender) (store.PushCredentials, error) {
	if len(snd.CredentialsEncrypted) == 0 {
		return store.PushCredentials{}, nil
	}
	plain, err := secret.OpenWith(w.secretKeyring, w.secretKey, snd.CredentialsEncrypted)
	if err != nil {
		return store.PushCredentials{}, err
	}
	return store.UnmarshalPushCredentials(plain)
}

func senderCacheKey(snd store.PushSender) string {
	return snd.ID + "@" + snd.UpdatedAt.Format("2006-01-02T15:04:05.999999999Z07:00")
}

func (w *Worker) fcmSender(snd store.PushSender, cfg store.PushSenderConfig, creds store.PushCredentials) (*pushprovider.FCMSender, error) {
	key := senderCacheKey(snd)
	w.mu.Lock()
	if w.fcmCache == nil {
		w.fcmCache = map[string]*pushprovider.FCMSender{}
	}
	if s, ok := w.fcmCache[key]; ok {
		w.mu.Unlock()
		return s, nil
	}
	w.mu.Unlock()
	tokenURI := creds.TokenURI
	if w.fcmTokenURL != "" {
		tokenURI = w.fcmTokenURL
	}
	s, err := pushprovider.NewFCMSender(pushprovider.FCMConfig{
		ProjectID: cfg.ProjectID, Email: creds.Email(), PrivateKeyPEM: creds.PrivateKey,
		TokenURI: tokenURI, SendURL: w.fcmSendURL,
	}, w.httpClient)
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	w.fcmCache[key] = s
	w.mu.Unlock()
	return s, nil
}

func (w *Worker) apnsSender(snd store.PushSender, cfg store.PushSenderConfig, creds store.PushCredentials) (*pushprovider.APNSSender, error) {
	key := senderCacheKey(snd)
	w.mu.Lock()
	if w.apnsCache == nil {
		w.apnsCache = map[string]*pushprovider.APNSSender{}
	}
	if s, ok := w.apnsCache[key]; ok {
		w.mu.Unlock()
		return s, nil
	}
	w.mu.Unlock()
	s, err := pushprovider.NewAPNSSender(pushprovider.APNSConfig{
		TeamID: cfg.TeamID, KeyID: cfg.KeyID, BundleID: cfg.BundleID,
		Production: cfg.Production, PrivateKeyPEM: creds.PrivateKey, BaseURL: w.apnsBaseURL,
	}, w.httpClient)
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	w.apnsCache[key] = s
	w.mu.Unlock()
	return s, nil
}

func strOrEmpty(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
