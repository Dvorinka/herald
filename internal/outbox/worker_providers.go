package outbox

import (
	"bytes"
	"context"
	"crypto"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/mailproto/dkim"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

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
		"message_id":     e.MessageID,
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
	plain, err := secret.OpenWith(w.secretKeyring, w.secretKey, row.CredentialsEncrypted)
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
		guard := w.guard
		if guard == nil {
			guard = netguard.NewDefault()
		}
		p, err := provider.NewSMTP("smtp", provider.SMTPConfig{
			Host: host, Port: port, Username: creds.Username, Password: creds.Password, Security: security, HELO: helo,
			DialContext: guard.DialContext,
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
			ServerToken: creds.ServerToken, MessageStream: creds.MessageStream, BaseURL: baseURL, HTTPClient: w.httpClient,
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
			APIKey: creds.APIKey, Domain: creds.Domain, BaseURL: baseURL, HTTPClient: w.httpClient,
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
			Region: region, AccessKeyID: creds.AccessKeyID, SecretAccessKey: creds.SecretAccessKey, BaseURL: baseURL, HTTPClient: w.httpClient,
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
			APIKey: creds.APIKey, BaseURL: baseURL, HTTPClient: w.httpClient,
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
			APIKey: creds.APIKey, ProjectID: creds.ProjectID, Region: region, BaseURL: baseURL, HTTPClient: w.httpClient,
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
		guard := w.guard
		if guard == nil {
			guard = netguard.NewDefault()
		}
		p, err := provider.NewDirect(provider.DirectConfig{HELO: helo, ProxyURL: w.directProxy, LocalAddr: w.directBind, LocalAddrs: w.directBinds, Guard: guard})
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
			APIToken: creds.APIToken, AccountID: creds.AccountID, BaseURL: baseURL, HTTPClient: w.httpClient,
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
			APIKey: creds.APIKey, BaseURL: baseURL, HTTPClient: w.httpClient,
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
			APIKey: creds.APIKey, BaseURL: baseURL, HTTPClient: w.httpClient,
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
			APIKey: creds.APIKey, SecretKey: creds.SigningKey, BaseURL: baseURL, HTTPClient: w.httpClient,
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
			APIKey: creds.APIKey, BaseURL: baseURL, HTTPClient: w.httpClient,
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
			AccessToken: creds.AccessToken, User: creds.UserID, BaseURL: baseURL, HTTPClient: w.httpClient,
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
			AccessToken: creds.AccessToken, User: creds.UserID, BaseURL: baseURL, HTTPClient: w.httpClient,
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
			APIKey: creds.APIKey, BaseURL: baseURL, HTTPClient: w.httpClient,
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
			AccessKey: creds.AccessKey, SenderAddress: creds.SenderAddress, BaseURL: baseURL, HTTPClient: w.httpClient,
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
		return parseDKIMSignerWith(w.secretKeyring, w.secretKey, d.DKIMPrivateEncrypted)
	}
	key := dkimCacheKeyFor(d.ID, d.DKIMSelector, d.DKIMPrivateEncrypted)
	return w.dkimCache.getOrParse(key, func() (crypto.Signer, error) {
		return parseDKIMSignerWith(w.secretKeyring, w.secretKey, d.DKIMPrivateEncrypted)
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
