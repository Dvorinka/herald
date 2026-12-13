package store

import (
	"context"
	"fmt"
	"time"
)

// AllowAttempt records one throttled attempt (a sign-in, an invite
// acceptance) against subject in a fixed window and reports whether it
// is within limit, plus how long to wait when it is not. Attempts count
// atomically in rate_limit_buckets under a "login:" subject namespace,
// with tokens as the window count and updated_at as the window start
// (rate-limit buckets under other subjects never touch these rows), so
// the limit is one budget shared by every replica instead of a
// per-process counter an attacker could multiply by spreading attempts
// across replicas.
func (s *Store) AllowAttempt(ctx context.Context, subject string, limit int, window time.Duration) (bool, time.Duration, error) {
	if limit <= 0 {
		return true, 0, nil
	}
	subject = "login:" + subject
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, 0, fmt.Errorf("login throttle begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // already committed on success paths
	if _, err := tx.Exec(ctx, `
		INSERT INTO rate_limit_buckets (subject, tokens, updated_at)
		VALUES ($1, 0, now())
		ON CONFLICT (subject) DO NOTHING`, subject); err != nil {
		return false, 0, fmt.Errorf("login throttle bucket %s: %w", subject, err)
	}
	var tokens float64
	var updatedAt, dbNow time.Time
	if err := tx.QueryRow(ctx, `
		SELECT tokens, updated_at, clock_timestamp()
		FROM rate_limit_buckets WHERE subject = $1 FOR UPDATE`, subject,
	).Scan(&tokens, &updatedAt, &dbNow); err != nil {
		return false, 0, fmt.Errorf("login throttle read %s: %w", subject, err)
	}
	elapsed := dbNow.Sub(updatedAt)
	if elapsed >= window {
		if _, err := tx.Exec(ctx, `
			UPDATE rate_limit_buckets SET tokens = 1, updated_at = $2 WHERE subject = $1`, subject, dbNow); err != nil {
			return false, 0, fmt.Errorf("login throttle reset %s: %w", subject, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return false, 0, fmt.Errorf("login throttle commit: %w", err)
		}
		return true, 0, nil
	}
	count := int(tokens) + 1
	if _, err := tx.Exec(ctx, `
		UPDATE rate_limit_buckets SET tokens = $2 WHERE subject = $1`, subject, count); err != nil {
		return false, 0, fmt.Errorf("login throttle count %s: %w", subject, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, 0, fmt.Errorf("login throttle commit: %w", err)
	}
	if count > limit {
		return false, window - elapsed, nil
	}
	return true, 0, nil
}
