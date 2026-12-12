// Package broadcast fans broadcasts out to their audiences. Each pass
// prepares one batch of sends (through the shared email-create path, so
// suppressions and events behave exactly as for API sends) and sleeps
// briefly, which keeps transactional mail from queueing behind a large
// broadcast. Claims use FOR UPDATE SKIP LOCKED, so replicas are safe.
package broadcast

import (
	"context"
	"log/slog"
	"time"

	"github.com/Dvorinka/herald/internal/store"
)

type Worker struct {
	store    *store.Store
	log      *slog.Logger
	interval time.Duration
	opts     store.FanOutOptions
}

func New(st *store.Store, log *slog.Logger, opts store.FanOutOptions) *Worker {
	return &Worker{store: st, log: log, interval: time.Second, opts: opts}
}

func (w *Worker) Run(ctx context.Context) {
	for {
		for {
			progress, err := w.store.FanOutBroadcastOnce(ctx, w.opts)
			if err != nil {
				w.log.ErrorContext(ctx, "broadcast pass", "error", err)
			}
			if !progress || ctx.Err() != nil {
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
