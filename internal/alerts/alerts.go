// Package alerts evaluates per-project bounce/complaint thresholds and
// delivers breach notices (ROADMAP v0.5). Rates reuse the stats overview
// definitions over the trailing 24h window: bounced/sent and complained/sent
// from the same EmailStats aggregation the gauges read. One notice fires per
// breach episode (alert_states dedup); clearing an episode sends nothing.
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
	"time"

	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/store"
)

const (
	KindBounceRate    = "bounce_rate"
	KindComplaintRate = "complaint_rate"

	windowName      = "24h"
	defaultInterval = 5 * time.Minute
)

type Evaluator struct {
	store    *store.Store
	log      *slog.Logger
	guard    *netguard.Guard
	client   *http.Client
	interval time.Duration
	// fallbackDomain is the instance bounce domain, used for the alert
	// sender when the project has no sending domain of its own.
	fallbackDomain string
	// now is the evaluation clock; tests drive it to move the 24h window.
	now func() time.Time
}

func New(st *store.Store, log *slog.Logger, guard *netguard.Guard, fallbackDomain string) *Evaluator {
	if guard == nil {
		guard = netguard.NewDefault()
	}
	return &Evaluator{
		store:          st,
		log:            log,
		guard:          guard,
		client:         guard.HTTPClient(10 * time.Second),
		interval:       defaultInterval,
		fallbackDomain: fallbackDomain,
		now:            time.Now,
	}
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
}

// EvaluateOnce runs one evaluation pass at `now` over every project with a
// delivery target. A failing project or delivery is logged and never fails
// the pass for the remaining projects.
func (e *Evaluator) EvaluateOnce(ctx context.Context, now time.Time) error {
	targets, err := e.store.ListAlertTargets(ctx)
	if err != nil {
		return err
	}
	for _, target := range targets {
		if err := e.evaluateProject(ctx, target, now); err != nil {
			e.log.ErrorContext(ctx, "alert evaluation for project", "project_id", target.ProjectID, "error", err)
		}
	}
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
	for _, k := range kinds {
		rate := 0.0
		if stats.Totals.Sent > 0 {
			rate = float64(k.count) / float64(stats.Totals.Sent)
		}
		if err := e.evaluateKind(ctx, firing{
			target: target, kind: k.kind, rate: rate, threshold: k.threshold,
			count: k.count, sent: stats.Totals.Sent, firedAt: now,
		}); err != nil {
			e.log.ErrorContext(ctx, "alert evaluation", "project_id", target.ProjectID, "kind", k.kind, "error", err)
		}
	}
	return nil
}

func (e *Evaluator) evaluateKind(ctx context.Context, f firing) error {
	if f.rate > f.threshold {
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
	// The rate fell back under its threshold: end the episode silently. A
	// later breach fires a fresh notice.
	return e.store.ClearAlertState(ctx, f.target.ProjectID, f.kind, f.rate, f.firedAt)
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
	if kind == KindBounceRate {
		return "Bounce rate"
	}
	return "Complaint rate"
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
	text := fmt.Sprintf(`%s breached its alert threshold for project %s (%s, %s).

Kind: %s
Rate over the last 24h: %.2f%% (%d of %d sent)
Threshold: %.2f%%
Fired at: %s

This notice fires once per breach episode. It will not repeat while the rate stays over the threshold, and no recovery notice is sent when it clears.

— herald alerts
`, rateLabel(f.kind), f.target.Name, f.target.Slug, f.target.ProjectID,
		f.kind, f.rate*100, f.count, f.sent, f.threshold*100, f.firedAt.UTC().Format(time.RFC3339))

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
	// Text is the Slack-compatible message body; Slack incoming webhooks
	// render it and ignore the remaining fields.
	Text string `json:"text"`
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
		Text: fmt.Sprintf("[herald] %s alert for %s (%s): %.2f%% over %.2f%% threshold over the last 24h (%d of %d sent).",
			rateLabel(f.kind), f.target.Name, f.target.Slug, f.rate*100, f.threshold*100, f.count, f.sent),
	}
	body, err := json.Marshal(payload)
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
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4097))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("alert webhook answered %s", resp.Status)
	}
	return nil
}
