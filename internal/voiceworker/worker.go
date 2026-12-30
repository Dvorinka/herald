// Package voiceworker drains queued outbound voice_calls using FOR UPDATE
// SKIP LOCKED, enforces 'voice' DNC suppressions before every dial, promotes
// due scheduled calls, and retries transient provider failures.
package voiceworker

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Dvorinka/herald/internal/egress"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/voiceprovider"
)

const (
	Lease       = 2 * time.Minute
	maxAttempts = 5
)

type Worker struct {
	store         *store.Store
	secretKey     secret.Key
	secretKeyring *secret.Keyring
	log           *slog.Logger
	interval      time.Duration
	batch         int
	concurrency   int
	lease         time.Duration
	publicURL     string
	httpClient    *http.Client
	guard         *netguard.Guard
	dailyCap      int
	newSender     func(store.VoiceSender, voiceprovider.Credentials, voiceprovider.Config) (voiceprovider.Sender, error)
}

type Option func(*Worker)

func WithInterval(d time.Duration) Option {
	return func(w *Worker) { w.interval = d }
}

func WithPublicURL(u string) Option {
	return func(w *Worker) { w.publicURL = strings.TrimRight(strings.TrimSpace(u), "/") }
}

func WithHTTPClient(c *http.Client) Option {
	return func(w *Worker) {
		if c != nil {
			w.httpClient = c
		}
	}
}

// WithKeyring enables versioned keyring decryption for rotated voice credentials.
func WithKeyring(kr *secret.Keyring) Option {
	return func(w *Worker) { w.secretKeyring = kr }
}

// WithGuard sets the netguard policy re-checked for attachment/audio URLs
// immediately before provider handoff.
func WithGuard(g *netguard.Guard) Option {
	return func(w *Worker) {
		if g != nil {
			w.guard = g
		}
	}
}

// WithDailyCap bounds live dials per project per UTC day; zero disables the
// cap. Calls over the cap are retried after the next UTC midnight.
func WithDailyCap(n int) Option {
	return func(w *Worker) { w.dailyCap = n }
}

// WithConcurrency bounds how many claimed voice calls are dialed at once.
func WithConcurrency(n int) Option {
	return func(w *Worker) {
		if n < 1 {
			n = 1
		}
		w.concurrency = n
	}
}

func New(st *store.Store, key secret.Key, log *slog.Logger, opts ...Option) *Worker {
	w := &Worker{
		store:       st,
		secretKey:   key,
		log:         log,
		interval:    time.Second,
		batch:       10,
		concurrency: 4,
		lease:       Lease,
		guard:       netguard.NewDefault(),
		httpClient:  netguard.NewDefault().HTTPClient(30 * time.Second),
	}
	w.newSender = func(snd store.VoiceSender, creds voiceprovider.Credentials, cfg voiceprovider.Config) (voiceprovider.Sender, error) {
		return voiceprovider.New(snd.Kind, creds, cfg, snd.FromNumber, w.httpClient)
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
				w.log.ErrorContext(ctx, "voice worker pass", "error", err)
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
	reclaimed, err := w.store.ReclaimExpiredVoiceCalls(ctx, w.lease)
	if err != nil {
		return false, err
	}
	promoted, err := w.store.PromoteDueScheduledVoiceCalls(ctx)
	if err != nil {
		return false, err
	}
	calls, err := w.store.ClaimVoiceCallBatch(ctx, w.batch)
	if err != nil {
		return false, err
	}
	// Reserve today's dial budget per project before concurrent dials start;
	// calls over the cap are requeued for the next UTC day.
	dialable := make([]store.VoiceCall, 0, len(calls))
	if w.dailyCap > 0 {
		dayStart := time.Now().UTC().Truncate(24 * time.Hour)
		budget := map[string]int{}
		for _, c := range calls {
			left, ok := budget[c.ProjectID]
			if !ok {
				dialed, err := w.store.CountVoiceCallsDialedSince(ctx, c.ProjectID, dayStart)
				if err != nil {
					return false, err
				}
				left = max(w.dailyCap-dialed, 0)
			}
			if left == 0 {
				if err := w.store.MarkVoiceCallRetry(ctx, c.ID, "daily voice call cap reached", time.Until(dayStart.Add(24*time.Hour))); err != nil {
					w.log.ErrorContext(ctx, "defer voice call over daily cap", "error", err, "call_id", c.ID)
				}
				continue
			}
			budget[c.ProjectID] = left - 1
			dialable = append(dialable, c)
		}
	} else {
		dialable = append(dialable, calls...)
	}
	n := w.concurrency
	if n > len(dialable) {
		n = len(dialable)
	}
	if n < 1 {
		n = 1
	}
	sem := make(chan struct{}, n)
	var wg sync.WaitGroup
	for _, call := range dialable {
		wg.Add(1)
		go func(c store.VoiceCall) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if err := w.dial(ctx, c); err != nil {
				w.log.ErrorContext(ctx, "voice dial", "error", err, "call_id", c.ID)
			}
		}(call)
	}
	wg.Wait()
	return len(calls) > 0 || promoted > 0 || reclaimed > 0, nil
}

func (w *Worker) dial(ctx context.Context, call store.VoiceCall) error {
	ctx = egress.WithScope(ctx, call.ProjectID)
	if call.Mode == "test" {
		// Defense in depth: test-mode rows are never claimed, never dialed.
		return nil
	}
	// Always re-check DNC voice suppression before dialing a provider.
	hits, err := w.store.SuppressedAddressesForChannel(ctx, call.ProjectID, "voice", []string{call.ToNumber})
	if err != nil {
		return err
	}
	if sup, ok := hits[call.ToNumber]; ok && sup.Type == "voice" {
		return w.store.MarkVoiceCallSuppressed(ctx, call.ID)
	}
	if call.SenderID == nil {
		return errors.New("voice call has no sender")
	}
	snd, err := w.store.GetVoiceSender(ctx, call.ProjectID, *call.SenderID)
	if err != nil {
		return w.store.MarkVoiceCallFailed(ctx, call.ID, "voice sender not found")
	}
	if !snd.Enabled {
		return w.store.MarkVoiceCallFailed(ctx, call.ID, "voice sender is disabled")
	}
	var creds voiceprovider.Credentials
	if len(snd.CredentialsEncrypted) > 0 {
		plain, err := secret.OpenWith(w.secretKeyring, w.secretKey, snd.CredentialsEncrypted)
		if err != nil {
			return w.store.MarkVoiceCallFailed(ctx, call.ID, "voice sender credentials cannot be read")
		}
		if err := json.Unmarshal(plain, &creds); err != nil {
			return w.store.MarkVoiceCallFailed(ctx, call.ID, "voice sender credentials are invalid")
		}
	}
	var cfg voiceprovider.Config
	if len(snd.ConfigJSON) > 0 {
		_ = json.Unmarshal(snd.ConfigJSON, &cfg)
	}
	adapter, err := w.newSender(snd, creds, cfg)
	if err != nil {
		return w.store.MarkVoiceCallFailed(ctx, call.ID, err.Error())
	}
	cbURL := ""
	if w.publicURL != "" {
		cbURL = w.publicURL + "/feedback/voice/" + snd.Kind + "/" + snd.ID
	}
	req := voiceprovider.DialRequest{
		ID:                call.ID,
		From:              call.FromNumber,
		To:                call.ToNumber,
		Record:            call.Record,
		StatusCallbackURL: cbURL,
	}
	if call.TTSText != nil {
		req.TTSText = *call.TTSText
	}
	if call.TTSVoice != nil {
		req.TTSVoice = *call.TTSVoice
	}
	if call.TTSLanguage != nil {
		req.TTSLanguage = *call.TTSLanguage
	}
	if call.AudioURL != nil {
		req.AudioURL = *call.AudioURL
	}
	// Re-validate the caller-supplied audio URL against current egress
	// policy before handing it to the provider: policy may have changed
	// after accept, or the row may pre-date the check.
	if req.AudioURL != "" {
		if err := w.guard.ValidateURL(ctx, req.AudioURL); err != nil {
			return w.store.MarkVoiceCallFailed(ctx, call.ID, "audio_url rejected by egress policy: "+err.Error())
		}
	}
	res, derr := adapter.Dial(ctx, req)
	if derr == nil {
		status := res.Status
		switch status {
		case "ringing", "in_progress", "completed":
		default:
			status = "dialing"
		}
		return w.store.MarkVoiceCallDialed(ctx, call.ID, res.ProviderCallID, status)
	}
	if voiceprovider.IsTransient(derr) && call.Attempts < maxAttempts {
		delay := time.Duration(call.Attempts*call.Attempts) * 5 * time.Second
		return w.store.MarkVoiceCallRetry(ctx, call.ID, derr.Error(), delay)
	}
	return w.store.MarkVoiceCallFailed(ctx, call.ID, derr.Error())
}
