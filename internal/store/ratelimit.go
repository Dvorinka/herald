package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// RateLimit holds the token-bucket sizes, in requests per minute. A bucket
// holds one minute's worth of tokens and refills at the same rate, so the
// per-minute value is both the sustained rate and the burst size. Zero
// disables that bucket.
type RateLimit struct {
	KeyPerMinute     int
	ProjectPerMinute int
}

// Enabled reports whether either bucket is switched on.
func (l RateLimit) Enabled() bool { return l.KeyPerMinute > 0 || l.ProjectPerMinute > 0 }

type bucket struct {
	subject string
	perMin  float64
	tokens  float64 // after refill
}

// AllowRate consumes one token from each enabled bucket for this request.
// When any bucket holds less than one token it consumes nothing, writes the
// refilled balances back, and returns the wait until every bucket holds a
// token again. Buckets are locked in a fixed order (key, then project) so
// concurrent replicas cannot deadlock.
func (s *Store) AllowRate(ctx context.Context, projectID, keyID string, lim RateLimit) (bool, time.Duration, error) {
	subjects := []bucket{}
	if lim.KeyPerMinute > 0 {
		subjects = append(subjects, bucket{subject: "key:" + keyID, perMin: float64(lim.KeyPerMinute)})
	}
	if lim.ProjectPerMinute > 0 {
		subjects = append(subjects, bucket{subject: "project:" + projectID, perMin: float64(lim.ProjectPerMinute)})
	}
	if len(subjects) == 0 {
		return true, 0, nil
	}

	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return false, 0, fmt.Errorf("rate limit begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // already committed on success paths

	var wait time.Duration
	allowed := true
	for i := range subjects {
		b := &subjects[i]
		if _, err := tx.Exec(ctx, `
			INSERT INTO rate_limit_buckets (subject, tokens, updated_at)
			VALUES ($1, $2, now())
			ON CONFLICT (subject) DO NOTHING`, b.subject, b.perMin); err != nil {
			return false, 0, fmt.Errorf("rate limit bucket %s: %w", b.subject, err)
		}
		var updatedAt, dbNow time.Time
		if err := tx.QueryRow(ctx, `
			SELECT tokens, updated_at, clock_timestamp()
			FROM rate_limit_buckets WHERE subject = $1 FOR UPDATE`, b.subject,
		).Scan(&b.tokens, &updatedAt, &dbNow); err != nil {
			return false, 0, fmt.Errorf("rate limit read %s: %w", b.subject, err)
		}
		elapsed := dbNow.Sub(updatedAt).Minutes()
		if elapsed < 0 {
			elapsed = 0
		}
		b.tokens += b.perMin * elapsed
		if b.tokens > b.perMin {
			b.tokens = b.perMin
		}
		if b.tokens < 1 {
			allowed = false
			if w := time.Duration((1 - b.tokens) / b.perMin * float64(time.Minute)); w > wait {
				wait = w
			}
		}
	}

	for i := range subjects {
		b := &subjects[i]
		tokens := b.tokens
		if allowed {
			tokens--
		}
		if _, err := tx.Exec(ctx, `
			UPDATE rate_limit_buckets SET tokens = $2, updated_at = clock_timestamp()
			WHERE subject = $1`, b.subject, tokens); err != nil {
			return false, 0, fmt.Errorf("rate limit write %s: %w", b.subject, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, 0, fmt.Errorf("rate limit commit: %w", err)
	}
	return allowed, wait, nil
}
