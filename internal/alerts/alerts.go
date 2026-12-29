// Package alerts evaluates per-project bounce/complaint thresholds, DNS
// drift and DNS blocklist listings and delivers breach notices (ROADMAP
// v0.5). Rates reuse the stats overview definitions over the trailing 24h
// window: bounced/sent and complained/sent from the same EmailStats
// aggregation the gauges read.
// DNS drift fires while any of the project's domains is flagged by the
// domain health checker. One notice fires per breach episode
// (alert_states dedup); clearing an episode sends nothing.
package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/store"
)

const (
	KindBounceRate    = "bounce_rate"
	KindComplaintRate = "complaint_rate"
	// KindDNSDrift fires when the daily domain health checker has flagged
	// at least one of the project's domains; it carries no rate threshold
	// (breach = any drifting domain) but shares the episode dedup.
	KindDNSDrift = "dns_drift"
	// KindDomainBlocklisted fires when the daily blocklist check has at
	// least one of the project's sending domains listed on a DNS
	// blocklist; like dns_drift it carries no rate threshold.
	KindDomainBlocklisted = "domain_blocklisted"
	// KindUsageLimit fires when this month's live email usage reaches the
	// project's configured alert percentage of its monthly limit.
	KindUsageLimit = "usage_limit"

	windowName         = "24h"
	defaultInterval    = 5 * time.Minute
	defaultConcurrency = 4
)

// Option customizes an Evaluator.
type Option func(*Evaluator)

// WithConcurrency bounds how many projects one pass evaluates at once.
// 1 restores the sequential pass. Default 4: each project's work is
// independent (stats/drift/blocklist reads, alert-state writes and a
// possible webhook POST with a 10s timeout), so a slow target on one
// project no longer serialises the whole pass.
func WithConcurrency(n int) Option {
	return func(e *Evaluator) {
		if n > 0 {
			e.concurrency = n
		}
	}
}

type Evaluator struct {
	store    *store.Store
	log      *slog.Logger
	guard    *netguard.Guard
	client   *http.Client
	interval time.Duration
	// fallbackDomain is the instance bounce domain, used for the alert
	// sender when the project has no sending domain of its own.
	fallbackDomain string
	concurrency    int
	// now is the evaluation clock; tests drive it to move the 24h window.
	now func() time.Time
}

func New(st *store.Store, log *slog.Logger, guard *netguard.Guard, fallbackDomain string, opts ...Option) *Evaluator {
	if guard == nil {
		guard = netguard.NewDefault()
	}
	e := &Evaluator{
		store:          st,
		log:            log,
		guard:          guard,
		client:         guard.HTTPClient(10 * time.Second),
		interval:       defaultInterval,
		concurrency:    defaultConcurrency,
		fallbackDomain: fallbackDomain,
		now:            time.Now,
	}
	for _, opt := range opts {
		opt(e)
	}
	return e
}

// Run evaluates once at startup (catching up after downtime), then on the
// interval, until the context ends.
func (e *Evaluator) Run(ctx context.Context) {
	e.once(ctx)
	t := time.NewTicker(e.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e.once(ctx)
		}
	}
}

func (e *Evaluator) once(ctx context.Context) {
	if err := e.EvaluateOnce(ctx, e.now()); err != nil {
		e.log.ErrorContext(ctx, "alert evaluation", "error", err)
	}
}

type firing struct {
	target    store.AlertTarget
	kind      string
	rate      float64
	threshold float64
	count     int
	sent      int
	firedAt   time.Time
	// domains names the flagged domains for a dns_drift or
	// domain_blocklisted firing.
	domains []string
	// resolved marks the one recovery notice sent when a firing episode
	// clears (see evaluateKind).
	resolved bool
}

// EvaluateOnce runs one evaluation pass at `now` over every project with a
// delivery target. A failing project or delivery is logged and never fails
// the pass for the remaining projects.
func (e *Evaluator) EvaluateOnce(ctx context.Context, now time.Time) error {
	targets, err := e.store.ListAlertTargets(ctx)
	if err != nil {
		return err
	}
	sem := make(chan struct{}, e.concurrency)
	var wg sync.WaitGroup
	for _, target := range targets {
		select {
		case <-ctx.Done():
			wg.Wait()
			return nil
		case sem <- struct{}{}:
		}
		wg.Add(1)
		go func(target store.AlertTarget) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := e.evaluateProject(ctx, target, now); err != nil {
				e.log.ErrorContext(ctx, "alert evaluation for project", "project_id", target.ProjectID, "error", err)
			}
		}(target)
	}
	wg.Wait()
	return nil
}

func (e *Evaluator) evaluateProject(ctx context.Context, target store.AlertTarget, now time.Time) error {
	stats, err := e.store.EmailStats(ctx, target.ProjectID, windowName, store.StatsFilter{}, now)
	if err != nil {
		return fmt.Errorf("read stats: %w", err)
	}
	kinds := []struct {
		kind      string
		count     int
		threshold float64
	}{
		{KindBounceRate, stats.Totals.Bounced, target.Thresholds.BounceRate},
		{KindComplaintRate, stats.Totals.Complained, target.Thresholds.ComplaintRate},
	}
	minSample := target.Thresholds.MinSampleSize
	if minSample <= 0 {
		minSample = store.DefaultAlertMinSampleSize
	}
	for _, k := range kinds {
		rate := 0.0
		if stats.Totals.Sent >= minSample && stats.Totals.Sent > 0 {
			rate = float64(k.count) / float64(stats.Totals.Sent)
		}
		if err := e.evaluateKind(ctx, firing{
			target: target, kind: k.kind, rate: rate, threshold: k.threshold,
			count: k.count, sent: stats.Totals.Sent, firedAt: now,
		}); err != nil {
			e.log.ErrorContext(ctx, "alert evaluation", "project_id", target.ProjectID, "kind", k.kind, "error", err)
		}
	}
	if err := e.evaluateDrift(ctx, target, now); err != nil {
		e.log.ErrorContext(ctx, "alert evaluation", "project_id", target.ProjectID, "kind", KindDNSDrift, "error", err)
	}
	if err := e.evaluateBlocklisted(ctx, target, now); err != nil {
		e.log.ErrorContext(ctx, "alert evaluation", "project_id", target.ProjectID, "kind", KindDomainBlocklisted, "error", err)
	}
	if err := e.evaluateUsage(ctx, target, now); err != nil {
		e.log.ErrorContext(ctx, "alert evaluation", "project_id", target.ProjectID, "kind", KindUsageLimit, "error", err)
	}
	return nil
}

// evaluateUsage compares the project's monthly usage against the more
// constrained of its own and its organization's monthly limits.
func (e *Evaluator) evaluateUsage(ctx context.Context, target store.AlertTarget, now time.Time) error {
	in, err := e.store.UsageAlertInput(ctx, target.ProjectID)
	if err != nil {
		return fmt.Errorf("read usage alert input: %w", err)
	}
	if in.Percent <= 0 {
		return nil
	}
	used, limit := 0, 0
	best := -1.0
	if in.ProjectLimit > 0 {
		rate := float64(in.ProjectUsed) / float64(in.ProjectLimit)
		if rate > best {
			best, used, limit = rate, in.ProjectUsed, in.ProjectLimit
		}
	}
	if in.OrgLimit > 0 {
		rate := float64(in.OrgUsed) / float64(in.OrgLimit)
		if rate > best {
			best, used, limit = rate, in.OrgUsed, in.OrgLimit
		}
	}
	if limit <= 0 {
		return nil
	}
	return e.evaluateKind(ctx, firing{
		target: target, kind: KindUsageLimit, rate: best, threshold: float64(in.Percent) / 100,
		count: used, sent: limit, firedAt: now,
	})
}

// evaluateDrift maps the health checker's per-domain drift flags onto the
// shared episode machinery: any drifting domain is a breach (rate 1 over a
// zero threshold), none drifting clears the episode silently.
func (e *Evaluator) evaluateDrift(ctx context.Context, target store.AlertTarget, now time.Time) error {
	domains, err := e.store.DriftingDomainNames(ctx, target.ProjectID)
	if err != nil {
		return fmt.Errorf("list drifting domains: %w", err)
	}
	f := firing{target: target, kind: KindDNSDrift, threshold: 0, count: len(domains), firedAt: now, domains: domains}
	if len(domains) > 0 {
		f.rate = 1
	}
	return e.evaluateKind(ctx, f)
}

// evaluateBlocklisted maps the blocklist checker's per-domain listings onto
// the shared episode machinery: any listed domain is a breach (rate 1 over
// a zero threshold), none listed clears the episode silently.
func (e *Evaluator) evaluateBlocklisted(ctx context.Context, target store.AlertTarget, now time.Time) error {
	domains, err := e.store.BlocklistedDomainNames(ctx, target.ProjectID)
	if err != nil {
		return fmt.Errorf("list blocklisted domains: %w", err)
	}
	f := firing{target: target, kind: KindDomainBlocklisted, threshold: 0, count: len(domains), firedAt: now, domains: domains}
	if len(domains) > 0 {
		f.rate = 1
	}
	return e.evaluateKind(ctx, f)
}

// breached reports whether an alert's measure crossed its threshold. Usage
// alerts fire at the threshold itself, so an alert set to 100% fires when the
// monthly cap is reached instead of requiring usage past a blocked cap.
func (f firing) breached() bool {
	if f.kind == KindUsageLimit {
		return f.rate >= f.threshold
	}
	return f.rate > f.threshold
}

func (e *Evaluator) evaluateKind(ctx context.Context, f firing) error {
	if f.breached() {
		state, fired, err := e.store.TryFireAlertState(ctx, f.target.ProjectID, f.kind, f.rate, f.firedAt)
		if err != nil {
			return err
		}
		if !fired {
			return nil
		}
		f.firedAt = state.FiredAt
		e.deliver(ctx, f)
		return nil
	}
	state, err := e.store.GetAlertState(ctx, f.target.ProjectID, f.kind)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if state.ClearedAt != nil {
		return nil
	}
	// The rate fell back under its threshold: end the episode and send
	// the one [RESOLVED] recovery notice for it. The cleared state row
	// (checked above) makes the recovery once-only; a later breach fires
	// a fresh notice.
	if err := e.store.ClearAlertState(ctx, f.target.ProjectID, f.kind, f.rate, f.firedAt); err != nil {
		return err
	}
	f.resolved = true
	e.deliver(ctx, f)
	return nil
}

// deliver sends the email and webhook notices for one firing. Each leg is
// independent and failures are only logged: the alert_states row already
// marks the episode as fired, so a failed leg is not retried next pass
// (at-most-once delivery keeps a flapping target from spamming).
func (e *Evaluator) deliver(ctx context.Context, f firing) {
	if len(f.target.Thresholds.AlertEmails) > 0 {
		if err := e.deliverEmail(ctx, f); err != nil {
			e.log.ErrorContext(ctx, "alert email delivery", "project_id", f.target.ProjectID, "kind", f.kind, "error", err)
		}
	}
	if f.target.Thresholds.AlertWebhookURL != "" {
		if err := e.deliverWebhook(ctx, f); err != nil {
			e.log.ErrorContext(ctx, "alert webhook delivery", "project_id", f.target.ProjectID, "kind", f.kind, "error", err)
		}
	}
}

func rateLabel(kind string) string {
	switch kind {
	case KindBounceRate:
		return "Bounce rate"
	case KindDNSDrift:
		return "DNS drift"
	case KindDomainBlocklisted:
		return "Domain blocklisted"
	case KindUsageLimit:
		return "Monthly usage"
	}
	return "Complaint rate"
}

// noticeText renders the one-line summary of a firing for the webhook
// payload and the email body.
func (f firing) noticeText() string {
	if f.resolved {
		label := rateLabel(f.kind)
		if f.kind == KindDNSDrift || f.kind == KindDomainBlocklisted {
			return fmt.Sprintf("[RESOLVED] [herald] %s alert for %s (%s) cleared: the flagged domains are no longer reported.", label, f.target.Name, f.target.Slug)
		}
		if f.kind == KindUsageLimit {
			return fmt.Sprintf("[RESOLVED] [herald] %s alert for %s (%s) cleared: %d of %d monthly messages used (%.2f%% is no longer over the %.2f%% alert).", label, f.target.Name, f.target.Slug, f.count, f.sent, f.rate*100, f.threshold*100)
		}
		return fmt.Sprintf("[RESOLVED] [herald] %s alert for %s (%s) cleared: %.2f%% is no longer over the %.2f%% threshold over the last 24h (%d of %d sent).", label, f.target.Name, f.target.Slug, f.rate*100, f.threshold*100, f.count, f.sent)
	}
	if f.kind == KindUsageLimit {
		return fmt.Sprintf("[herald] %s alert for %s (%s): %d of %d monthly messages used (%.2f%%, alert at %.2f%%).", rateLabel(f.kind), f.target.Name, f.target.Slug, f.count, f.sent, f.rate*100, f.threshold*100)
	}
	if f.kind == KindDNSDrift {
		return fmt.Sprintf("[herald] DNS drift alert for %s (%s): %d domain(s) no longer publish their verified DNS records: %s.",
			f.target.Name, f.target.Slug, f.count, strings.Join(f.domains, ", "))
	}
	if f.kind == KindDomainBlocklisted {
		return fmt.Sprintf("[herald] Domain blocklisted alert for %s (%s): %d domain(s) listed on DNS blocklists: %s.",
			f.target.Name, f.target.Slug, f.count, strings.Join(f.domains, ", "))
	}
	return fmt.Sprintf("[herald] %s alert for %s (%s): %.2f%% over %.2f%% threshold over the last 24h (%d of %d sent).",
		rateLabel(f.kind), f.target.Name, f.target.Slug, f.rate*100, f.threshold*100, f.count, f.sent)
}

func (e *Evaluator) deliverEmail(ctx context.Context, f firing) error {
	sender, err := e.alertSender(ctx, f.target.ProjectID)
	if err != nil {
		return err
	}
	if sender == "" {
		return fmt.Errorf("no sending domain for the alert sender and no fallback domain configured")
	}
	subject := fmt.Sprintf("[herald] %s alert for %s: %.2f%% over %.2f%% threshold (24h)",
		rateLabel(f.kind), f.target.Slug, f.rate*100, f.threshold*100)
	detail := fmt.Sprintf("Rate over the last 24h: %.2f%% (%d of %d sent)\nThreshold: %.2f%%", f.rate*100, f.count, f.sent, f.threshold*100)
	lead := fmt.Sprintf("%s breached its alert threshold for project %s (%s, %s).", rateLabel(f.kind), f.target.Name, f.target.Slug, f.target.ProjectID)
	if f.kind == KindDNSDrift {
		subject = fmt.Sprintf("[herald] DNS drift alert for %s: %d domain(s) changed", f.target.Slug, f.count)
		lead = fmt.Sprintf("The daily DNS check found published records no longer match what was verified for project %s (%s, %s).", f.target.Name, f.target.Slug, f.target.ProjectID)
		detail = fmt.Sprintf("Drifting domains: %s", strings.Join(f.domains, ", "))
	}
	if f.kind == KindDomainBlocklisted {
		subject = fmt.Sprintf("[herald] Domain blocklisted alert for %s: %d domain(s) listed", f.target.Slug, f.count)
		lead = fmt.Sprintf("The daily blocklist check found a sending domain listed on a DNS blocklist for project %s (%s, %s).", f.target.Name, f.target.Slug, f.target.ProjectID)
		detail = fmt.Sprintf("Blocklisted domains: %s", strings.Join(f.domains, ", "))
	}
	if f.kind == KindUsageLimit {
		detail = fmt.Sprintf("Monthly live email usage: %d of %d (%.2f%%)\nAlert threshold: %.2f%%", f.count, f.sent, f.rate*100, f.threshold*100)
		if f.resolved {
			subject = fmt.Sprintf("[herald] [RESOLVED] %s alert for %s", rateLabel(f.kind), f.target.Slug)
			lead = fmt.Sprintf("%s for project %s (%s, %s) is back under its alert threshold.", rateLabel(f.kind), f.target.Name, f.target.Slug, f.target.ProjectID)
		} else {
			subject = fmt.Sprintf("[herald] %s alert for %s: %d of %d messages (%.2f%%)", rateLabel(f.kind), f.target.Slug, f.count, f.sent, f.rate*100)
			lead = fmt.Sprintf("Project %s (%s, %s) has used %d of %d monthly live messages (%.2f%%), over the %.2f%% alert threshold. Change the cap or alert level under Settings, Limits.", f.target.Name, f.target.Slug, f.target.ProjectID, f.count, f.sent, f.rate*100, f.threshold*100)
		}
	} else if f.resolved {
		subject = fmt.Sprintf("[herald] [RESOLVED] %s alert for %s", rateLabel(f.kind), f.target.Slug)
		lead = fmt.Sprintf("%s for project %s (%s, %s) is back under its alert threshold.", rateLabel(f.kind), f.target.Name, f.target.Slug, f.target.ProjectID)
		detail = fmt.Sprintf("Rate over the last 24h: %.2f%% (%d of %d sent)\nThreshold: %.2f%%", f.rate*100, f.count, f.sent, f.threshold*100)
		if f.kind == KindDNSDrift || f.kind == KindDomainBlocklisted {
			detail = "No domains are currently flagged."
		}
	}
	text := fmt.Sprintf(`%s

Kind: %s
%s
Fired at: %s

This notice fires once per breach episode. It will not repeat while the problem persists; a [RESOLVED] notice is sent when it clears.

— herald alerts
`, lead, f.kind, detail, f.firedAt.UTC().Format(time.RFC3339))

	// Mirror normal sends: suppressed addresses are dropped before the row
	// is queued, and the outbox rechecks suppression before provider handoff.
	hits, err := e.store.SuppressedAddresses(ctx, f.target.ProjectID, f.target.Thresholds.AlertEmails)
	if err != nil {
		return fmt.Errorf("check suppressions: %w", err)
	}
	var to []string
	dropped := map[string]store.Suppression{}
	for _, addr := range f.target.Thresholds.AlertEmails {
		if sup, blocked := hits[addr]; blocked {
			dropped[addr] = sup
		} else {
			to = append(to, addr)
		}
	}
	in := store.CreateEmailInput{
		ProjectID: f.target.ProjectID, Sender: sender, Subject: subject, Text: &text,
		To: to, Dropped: dropped, Tags: map[string]string{"alert": f.kind},
	}
	if _, _, err := e.store.CreateEmail(ctx, in); err != nil {
		return fmt.Errorf("queue alert email: %w", err)
	}
	return nil
}

// alertSender picks the From for alert mail: alerts@ on the project's first
// sending domain (verified first — ListDomains is name-ordered), then the
// instance fallback domain. An empty result skips mail delivery.
func (e *Evaluator) alertSender(ctx context.Context, projectID string) (string, error) {
	domains, err := e.store.ListDomains(ctx, projectID)
	if err != nil {
		return "", fmt.Errorf("list domains: %w", err)
	}
	pick := ""
	for _, d := range domains {
		if !d.Sending {
			continue
		}
		if d.Status == "verified" {
			pick = d.Name
			break
		}
		if pick == "" {
			pick = d.Name
		}
	}
	if pick == "" {
		pick = e.fallbackDomain
	}
	if pick == "" {
		return "", nil
	}
	return fmt.Sprintf("Herald Alerts <alerts@%s>", pick), nil
}

type webhookPayload struct {
	Kind      string  `json:"kind"`
	ProjectID string  `json:"project_id"`
	Rate      float64 `json:"rate"`
	Threshold float64 `json:"threshold"`
	FiredAt   string  `json:"fired_at"`
	// Domains names the flagged domains; present only for dns_drift and
	// domain_blocklisted.
	Domains []string `json:"domains,omitempty"`
	// Text is the Slack-compatible message body; Slack incoming webhooks
	// render it and ignore the remaining fields.
	Text string `json:"text"`
	// Alert names the alert kind for generic consumers; the native
	// Discord/Teams/Telegram shapes below carry the text in their own
	// fields and omit the rest.
	Alert string `json:"alert"`
}

func (e *Evaluator) deliverWebhook(ctx context.Context, f firing) error {
	rawURL := f.target.Thresholds.AlertWebhookURL
	if err := e.guard.ValidateURL(ctx, rawURL); err != nil {
		return err
	}
	payload := webhookPayload{
		Kind:      f.kind,
		ProjectID: f.target.ProjectID,
		Rate:      f.rate,
		Threshold: f.threshold,
		FiredAt:   f.firedAt.UTC().Format(time.RFC3339),
		Domains:   f.domains,
		Text:      f.noticeText(),
		Alert:     f.kind,
	}
	body, err := marshalAlertWebhook(rawURL, payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.client.Do(req)
	if err != nil {
		// Alert webhook URLs routinely embed bearer-like secrets (Slack,
		// Discord, Teams, Telegram); *url.Error includes the full URL, so
		// strip it before the error reaches logs.
		var ue *url.Error
		if errors.As(err, &ue) {
			return fmt.Errorf("alert webhook request failed: %v", ue.Err)
		}
		return fmt.Errorf("alert webhook request failed")
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4097))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("alert webhook answered %s", resp.Status)
	}
	return nil
}

// alertWebhookFormat names the native payload shape for a target URL.
type alertWebhookFormat string

const (
	alertFormatSlack    alertWebhookFormat = "slack"
	alertFormatDiscord  alertWebhookFormat = "discord"
	alertFormatTeams    alertWebhookFormat = "teams"
	alertFormatTelegram alertWebhookFormat = "telegram"
)

// detectAlertFormat classifies a webhook target URL: Discord and
// Teams/Power Automate and Telegram get their native shapes, everything
// else (Slack and generic) keeps the default payload.
func detectAlertFormat(rawURL string) alertWebhookFormat {
	u, err := url.Parse(rawURL)
	if err != nil {
		return alertFormatSlack
	}
	host := strings.ToLower(u.Hostname())
	path := strings.ToLower(u.Path)
	switch {
	case (host == "discord.com" || host == "discordapp.com") && strings.Contains(path, "/api/webhooks/"):
		return alertFormatDiscord
	case strings.HasSuffix(host, "webhook.office.com") || strings.HasSuffix(host, "logic.azure.com") || strings.HasSuffix(host, "powerplatform.com"):
		return alertFormatTeams
	case host == "api.telegram.org" && strings.Contains(path, "/sendmessage"):
		return alertFormatTelegram
	default:
		return alertFormatSlack
	}
}

// marshalAlertWebhook renders payload in the target's native shape.
// Slack/generic keeps the full webhookPayload (text + alert + metadata);
// Discord gets {"content": ...}, Teams an Adaptive Card message, and
// Telegram {"text": ...} plus any chat_id the target URL carries as a
// query parameter.
func marshalAlertWebhook(rawURL string, payload webhookPayload) ([]byte, error) {
	switch detectAlertFormat(rawURL) {
	case alertFormatDiscord:
		return json.Marshal(map[string]string{"content": payload.Text})
	case alertFormatTeams:
		return json.Marshal(map[string]any{
			"type": "message",
			"attachments": []any{
				map[string]any{
					"contentType": "application/vnd.microsoft.card.adaptive",
					"content": map[string]any{
						"$schema": "https://adaptivecards.io/schemas/adaptive-card.json",
						"type":    "AdaptiveCard",
						"version": "1.2",
						"body": []any{
							map[string]any{"type": "TextBlock", "text": payload.Text, "wrap": true},
						},
					},
				},
			},
		})
	case alertFormatTelegram:
		body := map[string]string{"text": payload.Text}
		if u, err := url.Parse(rawURL); err == nil {
			if chatID := u.Query().Get("chat_id"); chatID != "" {
				body["chat_id"] = chatID
			}
		}
		return json.Marshal(body)
	default:
		return json.Marshal(payload)
	}
}
