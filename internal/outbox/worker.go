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
	publicURL    string
	interval     time.Duration
}

func NewWorker(st *store.Store, p provider.Provider, log *slog.Logger, secretKey secret.Key, bounceDomain string, publicURL string) *Worker {
	return &Worker{store: st, provider: p, log: log, secretKey: secretKey, bounceDomain: bounceDomain, publicURL: publicURL, interval: time.Second}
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
	// The instance provider may be nil when every domain selects its own
	// provider row; the claim label is then only a fallback default.
	label := "none"
	if w.provider != nil {
		label = w.provider.Name()
	}
	e, claimed, err := w.store.ClaimEmail(ctx, label)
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

func (w *Worker) resolve(ctx context.Context, e store.Email, senderDomain string) (resolvedProvider, error) {
	var dom *store.Domain
	if d, err := w.store.DomainByName(ctx, e.ProjectID, senderDomain); err == nil {
		dom = &d
	} else if !errors.Is(err, store.ErrNotFound) {
		return resolvedProvider{}, err
	}
	label := "none"
	if dom != nil && dom.Provider != nil && *dom.Provider != "" {
		label = *dom.Provider
	}
	if dom != nil && dom.ProviderID != nil {
		row, err := w.store.GetProvider(ctx, e.ProjectID, *dom.ProviderID)
		if errors.Is(err, store.ErrNotFound) {
			return resolvedProvider{name: label, domain: dom}, fmt.Errorf("%w: the domain's provider no longer exists", errProviderUnusable)
		}
		if err != nil {
			return resolvedProvider{}, fmt.Errorf("read domain provider: %w", err)
		}
		p, err := w.buildProvider(row)
		if err != nil {
			return resolvedProvider{name: row.Type, domain: dom}, err
		}
		return resolvedProvider{provider: p, name: row.Type, id: row.ID, domain: dom}, nil
	}
	// Step 3: the project's default provider row.
	defaultID, err := w.store.ProjectDefaultProviderID(ctx, e.ProjectID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return resolvedProvider{}, fmt.Errorf("read project default provider: %w", err)
	}
	if defaultID != nil {
		row, err := w.store.GetProvider(ctx, e.ProjectID, *defaultID)
		if errors.Is(err, store.ErrNotFound) {
			return resolvedProvider{name: label, domain: dom}, fmt.Errorf("%w: the project default provider no longer exists", errProviderUnusable)
		}
		if err != nil {
			return resolvedProvider{}, fmt.Errorf("read project default provider: %w", err)
		}
		p, err := w.buildProvider(row)
		if err != nil {
			return resolvedProvider{name: row.Type, domain: dom}, err
		}
		return resolvedProvider{provider: p, name: row.Type, id: row.ID, domain: dom}, nil
	}
	if w.provider != nil {
		return resolvedProvider{provider: w.provider, name: w.provider.Name(), domain: dom}, nil
	}
	return resolvedProvider{name: label, domain: dom}, fmt.Errorf("%w: no outbound provider is configured for this domain", errProviderUnusable)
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
	default:
		return nil, fmt.Errorf("%w: unknown provider type %q", errProviderUnusable, row.Type)
	}
}

func (w *Worker) signIfDomain(ctx context.Context, e store.Email, raw []byte, resolved resolvedProvider) ([]byte, error) {
	// SES signs with Easy DKIM itself; herald never adds a second signature.
	if strings.EqualFold(resolved.name, "ses") {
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
	resolved, err := w.resolve(ctx, e, senderDomain)
	if err != nil {
		if errors.Is(err, errProviderUnusable) {
			return w.store.MarkEmailProviderFailed(ctx, e.ID, resolved.name, "No usable outbound provider is configured for this domain.", err.Error())
		}
		return err
	}
	// Mail queued or scheduled before the operator disabled sending for this
	// domain fails permanently here instead of being handed to a provider.
	// Test-mode rows are never claimed, so they are unaffected.
	if resolved.domain != nil && !resolved.domain.Sending {
		return w.store.MarkEmailProviderFailed(ctx, e.ID, resolved.name, "Sending is disabled for the domain "+resolved.domain.Name+".", "domain_sending_disabled")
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
	suppressionData := map[string]any{
		"detail":   fmt.Sprintf("Suppression check passed before provider handoff attempt %d", e.Attempts),
		"attempt":  e.Attempts,
		"provider": resolved.name,
	}
	if resolved.id != "" {
		suppressionData["provider_id"] = resolved.id
	}
	if _, err := w.store.RecordEvent(ctx, e.ProjectID, "email.suppression_checked", "email", e.ID, suppressionData); err != nil {
		return fmt.Errorf("record suppression check: %w", err)
	}
	// A forwarded inbound copy (RawMIME set) goes out byte for byte:
	// tracking rewrites and MIME rebuilding would both break the
	// original DKIM signature the copy relies on for DMARC alignment.
	// The envelope above is already rewritten — a forwarded copy has
	// exactly one recipient, so the recipient-bound return-path
	// rewrite applies whenever a bounce domain is configured.
	var raw []byte
	if e.RawMIME != nil {
		raw = e.RawMIME
	} else {
		e = w.applyTracking(ctx, e)
		raw, err = provider.BuildMIME(e, to, cc)
		if err != nil {
			return w.store.MarkEmailFailed(ctx, e.ID, err.Error(), "invalid_message")
		}
	}
	raw, err = w.signIfDomain(ctx, e, raw, resolved)
	if err != nil {
		return w.store.MarkEmailFailed(ctx, e.ID, "The domain signing key could not be used.", "dkim_error")
	}
	providerID, err := resolved.provider.Send(ctx, provider.Message{ID: e.ID, From: envelopeFrom, To: to, CC: cc, BCC: bcc, Raw: raw})
	if err == nil {
		if providerID == "" {
			providerID = resolved.name + ":" + e.ID
		}
		return w.store.MarkEmailSent(ctx, e.ID, resolved.name, providerID, providerID)
	}
	if provider.IsTransient(err) {
		if next, ok := retryAt(e.Attempts); ok {
			return w.store.MarkEmailRetry(ctx, e.ID, resolved.name, err.Error(), next)
		}
		return w.store.MarkEmailProviderFailed(ctx, e.ID, resolved.name, "The provider could not be reached after every retry.", err.Error())
	}
	if recipient := provider.RejectedRecipient(err); recipient != "" {
		if err := w.autoSuppressBounce(ctx, e.ProjectID, recipient, err.Error()); err != nil {
			w.log.ErrorContext(ctx, "create bounce suppression", "email_id", e.ID, "error", err)
		}
	}
	return w.store.MarkEmailProviderFailed(ctx, e.ID, resolved.name, "The provider rejected the message.", err.Error())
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
