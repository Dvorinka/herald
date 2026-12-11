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
	"time"

	"github.com/emersion/go-msgauth/dkim"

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
	interval     time.Duration
}

func NewWorker(st *store.Store, p provider.Provider, log *slog.Logger, secretKey secret.Key, bounceDomain string) *Worker {
	return &Worker{store: st, provider: p, log: log, secretKey: secretKey, bounceDomain: bounceDomain, interval: time.Second}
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

// ProcessOnce handles at most one due email. It reports whether one was claimed.
func (w *Worker) ProcessOnce(ctx context.Context) (bool, error) {
	if w.provider == nil {
		return false, nil
	}
	e, claimed, err := w.store.ClaimEmail(ctx, w.provider.Name())
	if err != nil {
		return false, err
	}
	if !claimed {
		return false, nil
	}
	if err := w.send(ctx, e); err != nil {
		return true, err
	}
	return true, nil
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

func (w *Worker) signIfDomain(ctx context.Context, e store.Email, raw []byte) ([]byte, error) {
	if w.provider != nil && strings.EqualFold(w.provider.Name(), "ses") {
		return raw, nil
	}
	_, domain, err := envelopeSender(e.Sender)
	if err != nil {
		return nil, err
	}
	d, err := w.store.DomainByName(ctx, e.ProjectID, domain)
	if errors.Is(err, store.ErrNotFound) {
		return raw, nil
	}
	if err != nil {
		return nil, err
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
	envelopeFrom, _, err := envelopeSender(e.Sender)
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
	if w.bounceDomain != "" && recipientCount == 1 {
		recipient := ""
		for _, rcpts := range [][]string{to, cc, bcc} {
			if len(rcpts) == 1 {
				recipient = rcpts[0]
			}
		}
		envelopeFrom = bounce.Address(w.secretKey, e.ProjectID, e.ID, recipient, w.bounceDomain)
	}
	if _, err := w.store.RecordEvent(ctx, e.ProjectID, "email.suppression_checked", "email", e.ID, map[string]any{
		"detail":   fmt.Sprintf("Suppression check passed before provider handoff attempt %d", e.Attempts),
		"attempt":  e.Attempts,
		"provider": w.provider.Name(),
	}); err != nil {
		return fmt.Errorf("record suppression check: %w", err)
	}
	raw, err := provider.BuildMIME(e, to, cc)
	if err != nil {
		return w.store.MarkEmailFailed(ctx, e.ID, err.Error(), "invalid_message")
	}
	raw, err = w.signIfDomain(ctx, e, raw)
	if err != nil {
		return w.store.MarkEmailFailed(ctx, e.ID, "The domain signing key could not be used.", "dkim_error")
	}
	providerID, err := w.provider.Send(ctx, provider.Message{ID: e.ID, From: envelopeFrom, To: to, CC: cc, BCC: bcc, Raw: raw})
	if err == nil {
		if providerID == "" {
			providerID = w.provider.Name() + ":" + e.ID
		}
		return w.store.MarkEmailSent(ctx, e.ID, w.provider.Name(), providerID, providerID)
	}
	if provider.IsTransient(err) {
		if next, ok := retryAt(e.Attempts); ok {
			return w.store.MarkEmailRetry(ctx, e.ID, w.provider.Name(), err.Error(), next)
		}
		return w.store.MarkEmailProviderFailed(ctx, e.ID, w.provider.Name(), "The provider could not be reached after every retry.", err.Error())
	}
	if recipient := provider.RejectedRecipient(err); recipient != "" {
		if err := w.autoSuppressBounce(ctx, e.ProjectID, recipient, err.Error()); err != nil {
			w.log.ErrorContext(ctx, "create bounce suppression", "email_id", e.ID, "error", err)
		}
	}
	return w.store.MarkEmailProviderFailed(ctx, e.ID, w.provider.Name(), "The provider rejected the message.", err.Error())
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
