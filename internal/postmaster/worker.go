package postmaster

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/store"
)

const (
	defaultPollInterval = 6 * time.Hour
	defaultLookbackDays = 7
)

// Worker periodically polls Postmaster Tools and saves daily snapshots for
// sending domains that exist in both Postmaster Tools and a Herald project.
type Worker struct {
	store        *store.Store
	client       *Client
	log          *slog.Logger
	interval     time.Duration
	lookbackDays int
	now          func() time.Time
}

// WorkerOption customizes a Worker.
type WorkerOption func(*Worker)

func WithInterval(d time.Duration) WorkerOption {
	return func(w *Worker) {
		if d > 0 {
			w.interval = d
		}
	}
}

func WithLookbackDays(days int) WorkerOption {
	return func(w *Worker) {
		if days > 0 {
			w.lookbackDays = days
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
		interval:     defaultPollInterval,
		lookbackDays: defaultLookbackDays,
		now:          time.Now,
	}
	for _, opt := range opts {
		opt(w)
	}
	return w
}

// Run performs an initial poll and then repeats on the configured interval.
func (w *Worker) Run(ctx context.Context) {
	if w == nil || w.client == nil || w.store == nil {
		return
	}
	if err := w.PollOnce(ctx); err != nil && ctx.Err() == nil {
		w.log.ErrorContext(ctx, "postmaster poll failed", "error", err)
	}
	t := time.NewTicker(w.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := w.PollOnce(ctx); err != nil && ctx.Err() == nil {
				w.log.ErrorContext(ctx, "postmaster poll failed", "error", err)
			}
		}
	}
}

// PollOnce runs one poll under an advisory lock so replicas do not duplicate
// work. Manual imports and other workers are never blocked.
func (w *Worker) PollOnce(ctx context.Context) error {
	if w == nil || w.client == nil || w.store == nil {
		return errors.New("postmaster worker is not configured")
	}
	release, locked, err := w.store.TryAdvisoryLock(ctx, "herald.postmaster-poll")
	if err != nil {
		return err
	}
	if !locked {
		w.log.InfoContext(ctx, "postmaster poll skipped: another replica holds the poll lock")
		return nil
	}
	defer release()

	domains, err := w.client.Domains(ctx)
	if err != nil {
		return err
	}
	if len(domains) == 0 {
		w.log.InfoContext(ctx, "postmaster poll: no domains registered in Postmaster Tools")
		return nil
	}
	wanted := make(map[string]bool, len(domains))
	for _, d := range domains {
		wanted[strings.ToLower(strings.TrimSpace(d))] = true
	}

	now := w.now().UTC()
	end := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	start := end.AddDate(0, 0, -(w.lookbackDays - 1))

	projects, err := w.store.ListProjects(ctx)
	if err != nil {
		return err
	}
	cache := make(map[string][]DailyStats)
	created := 0
	var firstErr error
	for _, p := range projects {
		projectDomains, err := w.store.ListDomains(ctx, p.ID)
		if err != nil {
			w.log.WarnContext(ctx, "postmaster list project domains", "project", p.Slug, "error", err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, d := range projectDomains {
			name := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(d.Name), "."))
			if !wanted[name] {
				continue
			}
			stats, ok := cache[name]
			if !ok {
				stats, err = w.client.QueryDailyStats(ctx, name, start, end)
				if err != nil {
					w.log.WarnContext(ctx, "postmaster query domain", "domain", name, "error", err)
					if firstErr == nil {
						firstErr = err
					}
					cache[name] = nil
					continue
				}
				cache[name] = stats
			}
			for _, day := range stats {
				summary, merr := json.Marshal(day.Values)
				if merr != nil {
					w.log.WarnContext(ctx, "postmaster encode summary", "domain", name, "error", merr)
					continue
				}
				payload, merr := json.Marshal(map[string]any{
					"date":   day.Date.Format("2006-01-02"),
					"values": day.Values,
				})
				if merr != nil {
					w.log.WarnContext(ctx, "postmaster encode payload", "domain", name, "error", merr)
					continue
				}
				inserted, serr := w.store.CreatePostmasterReport(ctx, p.ID, name, day.Date, summary, payload)
				if serr != nil {
					w.log.WarnContext(ctx, "postmaster store report", "domain", name, "error", serr)
					if firstErr == nil {
						firstErr = serr
					}
					continue
				}
				if inserted {
					created++
				}
			}
		}
	}
	w.log.InfoContext(ctx, "postmaster poll complete", "domains", len(domains), "reports_created", created)
	return firstErr
}
