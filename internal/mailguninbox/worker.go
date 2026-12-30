package mailguninbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/mail"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/store"
)

const (
	defaultInterval     = 24 * time.Hour
	defaultPollInterval = 30 * time.Second
	defaultMaxWait      = 20 * time.Minute
	defaultSubject      = "Herald inbox placement test"
	defaultHTML         = "<p>Herald inbox placement test.</p>"
)

// Worker runs a periodic Mailgun Inbox Placement test for one configured
// sender domain and stores completed results as seed deliverability reports.
type Worker struct {
	store        *store.Store
	client       *Client
	log          *slog.Logger
	from         string
	subject      string
	seedList     string
	interval     time.Duration
	pollInterval time.Duration
	maxWait      time.Duration
	now          func() time.Time
}

// WorkerOption customizes a Worker.
type WorkerOption func(*Worker)

func WithFrom(addr string) WorkerOption {
	return func(w *Worker) { w.from = strings.TrimSpace(addr) }
}

func WithSubject(subject string) WorkerOption {
	return func(w *Worker) {
		if v := strings.TrimSpace(subject); v != "" {
			w.subject = v
		}
	}
}

func WithSeedList(id string) WorkerOption {
	return func(w *Worker) { w.seedList = strings.TrimSpace(id) }
}

func WithInterval(d time.Duration) WorkerOption {
	return func(w *Worker) {
		if d > 0 {
			w.interval = d
		}
	}
}

func WithPollInterval(d time.Duration) WorkerOption {
	return func(w *Worker) {
		if d > 0 {
			w.pollInterval = d
		}
	}
}

func WithMaxWait(d time.Duration) WorkerOption {
	return func(w *Worker) {
		if d > 0 {
			w.maxWait = d
		}
	}
}

func WithClock(now func() time.Time) WorkerOption {
	return func(w *Worker) {
		if now != nil {
			w.now = now
		}
	}
}

func NewWorker(st *store.Store, client *Client, log *slog.Logger, opts ...WorkerOption) *Worker {
	if log == nil {
		log = slog.Default()
	}
	w := &Worker{
		store:        st,
		client:       client,
		log:          log,
		subject:      defaultSubject,
		interval:     defaultInterval,
		pollInterval: defaultPollInterval,
		maxWait:      defaultMaxWait,
		now:          time.Now,
	}
	for _, opt := range opts {
		opt(w)
	}
	return w
}

// Run performs one test at startup and then repeats on the configured interval.
func (w *Worker) Run(ctx context.Context) {
	if w == nil || w.client == nil || w.store == nil {
		return
	}
	if err := w.PollOnce(ctx); err != nil && ctx.Err() == nil {
		w.log.ErrorContext(ctx, "mailgun inbox placement test failed", "error", err)
	}
	t := time.NewTicker(w.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := w.PollOnce(ctx); err != nil && ctx.Err() == nil {
				w.log.ErrorContext(ctx, "mailgun inbox placement test failed", "error", err)
			}
		}
	}
}

func fromDomain(addr string) string {
	if parsed, err := mail.ParseAddress(addr); err == nil {
		addr = parsed.Address
	}
	at := strings.LastIndex(addr, "@")
	if at < 0 || at == len(addr)-1 {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(addr[at+1:]), "."))
}

func (w *Worker) projectForDomain(ctx context.Context, domain string) (string, error) {
	projects, err := w.store.ListProjects(ctx)
	if err != nil {
		return "", err
	}
	for _, p := range projects {
		domains, err := w.store.ListDomains(ctx, p.ID)
		if err != nil {
			w.log.WarnContext(ctx, "mailgun inbox list project domains", "project", p.Slug, "error", err)
			continue
		}
		for _, d := range domains {
			if strings.EqualFold(strings.TrimSuffix(strings.TrimSpace(d.Name), "."), domain) {
				return p.ID, nil
			}
		}
	}
	return "", nil
}

type seedSummary struct {
	ResultID  string                   `json:"result_id"`
	Status    string                   `json:"status"`
	Inbox     int                      `json:"inbox"`
	Spam      int                      `json:"spam"`
	Missing   int                      `json:"missing"`
	Delivered int                      `json:"delivered"`
	Pending   int                      `json:"pending"`
	Total     int                      `json:"total"`
	InboxRate float64                  `json:"inbox_rate"`
	SpamRate  float64                  `json:"spam_rate"`
	Seeds     int                      `json:"seeds"`
	Providers map[string]ProviderStats `json:"providers,omitempty"`
}

func round4(v float64) float64 { return math.Round(v*10000) / 10000 }

func buildSummary(res Result) seedSummary {
	sum := seedSummary{
		ResultID: res.ResultID, Status: res.Status, Seeds: len(res.SeedResults),
		Providers: res.DeliveryStats,
	}
	for _, s := range res.DeliveryStats {
		sum.Inbox += s.Inbox
		sum.Spam += s.Spam
		sum.Missing += s.Missing
		sum.Delivered += s.Delivered
		sum.Pending += s.Pending
		total := s.Total
		if total == 0 {
			total = s.Inbox + s.Spam + s.Missing + s.Delivered + s.Pending
		}
		sum.Total += total
	}
	if sum.Total > 0 {
		sum.InboxRate = round4(float64(sum.Inbox) / float64(sum.Total))
		sum.SpamRate = round4(float64(sum.Spam) / float64(sum.Total))
	}
	return sum
}

func parseResultTime(raw string, fallback time.Time) time.Time {
	if t, err := time.Parse(time.RFC3339, strings.TrimSpace(raw)); err == nil {
		return t.UTC()
	}
	return fallback
}

// PollOnce runs one test under an advisory lock, waits for its result and
// stores one seed deliverability snapshot for the configured sender domain.
func (w *Worker) PollOnce(ctx context.Context) error {
	if w == nil || w.client == nil || w.store == nil {
		return errors.New("mailgun inbox worker is not configured")
	}
	domain := fromDomain(w.from)
	if domain == "" {
		return errors.New("mailgun inbox worker requires a valid from address")
	}
	release, locked, err := w.store.TryAdvisoryLock(ctx, "herald.mailgun-inbox")
	if err != nil {
		return err
	}
	if !locked {
		w.log.InfoContext(ctx, "mailgun inbox test skipped: another replica holds the lock")
		return nil
	}
	defer release()

	projectID, err := w.projectForDomain(ctx, domain)
	if err != nil {
		return err
	}
	if projectID == "" {
		w.log.InfoContext(ctx, "mailgun inbox test skipped: sender domain is not registered in any project", "domain", domain)
		return nil
	}
	started := w.now().UTC()
	resultID, err := w.client.RunTest(ctx, RunTestRequest{
		From: w.from, Subject: w.subject, HTML: defaultHTML, SeedList: w.seedList,
	})
	if err != nil {
		return err
	}
	deadline := time.NewTimer(w.maxWait)
	defer deadline.Stop()
	var res Result
	for {
		res, err = w.client.Result(ctx, resultID)
		if err != nil {
			return err
		}
		if res.Failed() {
			return fmt.Errorf("mailgun inbox test %s failed with status %q", resultID, res.Status)
		}
		if res.Complete() {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("mailgun inbox test %s timed out after %s with status %q", resultID, w.maxWait, res.Status)
		case <-time.After(w.pollInterval):
		}
	}
	summary, err := json.Marshal(buildSummary(res))
	if err != nil {
		return err
	}
	payload, err := json.Marshal(res)
	if err != nil {
		return err
	}
	periodStart := parseResultTime(res.CreatedAt, started)
	periodEnd := w.now().UTC()
	if periodEnd.Before(periodStart) {
		periodEnd = periodStart
	}
	if _, err := w.store.CreateDeliverabilityReport(ctx, projectID, store.DeliverabilityReportInput{
		Domain: domain, Kind: "seed", PeriodStart: periodStart, PeriodEnd: periodEnd,
		Source: "mailgun-inbox-placement", Summary: summary, Payload: payload,
	}); err != nil {
		return err
	}
	w.log.InfoContext(ctx, "mailgun inbox placement report stored", "domain", domain, "result_id", resultID)
	return nil
}
