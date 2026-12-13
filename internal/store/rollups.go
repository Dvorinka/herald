package store

import (
	"context"
	"fmt"
	"time"
)

// rollupTypes are the event types the dashboard stats aggregate (see
// statsWhere); rollups materialize the same set per UTC day.
var rollupTypes = []string{
	"email.sent", "email.delivered", "email.bounced", "email.complained",
	"email.failed", "email.suppressed", "inbound.received",
}

// RefreshEventRollups recomputes daily per-type subject counts for the
// trailing window [now-2d, now] (today included, so the current day stays
// fresh between nightly runs) and replaces those rows for every project.
// Events cannot arrive with a created_at older than the window in normal
// operation (provider feedback is written when received), so a 3-day
// trailing recompute converges; a full-history rebuild is one manual
// DELETE + this call with a wider window if ever needed.
func (s *Store) RefreshEventRollups(ctx context.Context, now time.Time) error {
	day := now.UTC().Truncate(24 * time.Hour)
	start := day.AddDate(0, 0, -2)
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin rollup refresh: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM event_daily_rollups WHERE day >= $1`, start); err != nil {
		return fmt.Errorf("clear rollup window: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO event_daily_rollups (project_id, day, type, subject_count)
		SELECT project_id, (created_at AT TIME ZONE 'UTC')::date, type, count(DISTINCT subject_id)
		FROM events
		WHERE created_at >= $1 AND type = ANY($2)
		GROUP BY 1, 2, 3`, start, rollupTypes); err != nil {
		return fmt.Errorf("rebuild rollup window: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit rollup refresh: %w", err)
	}
	return nil
}

// EventRollupDay is one project's pivoted counts for a UTC day.
type EventRollupDay struct {
	Day time.Time
	StatsCounts
	Received int
}

// ListEventRollups returns materialized days in [from, to] inclusive,
// ascending, only for days that have rows.
func (s *Store) ListEventRollups(ctx context.Context, projectID string, from, to time.Time) ([]EventRollupDay, error) {
	rows, err := s.db.Query(ctx, `
		SELECT day, type, subject_count FROM event_daily_rollups
		WHERE project_id = $1 AND day >= $2 AND day <= $3
		ORDER BY day`, projectID, from.Format("2006-01-02"), to.Format("2006-01-02"))
	if err != nil {
		return nil, fmt.Errorf("list event rollups: %w", err)
	}
	defer rows.Close()
	out := []EventRollupDay{}
	index := map[string]int{}
	for rows.Next() {
		var day time.Time
		var typ string
		var count int
		if err := rows.Scan(&day, &typ, &count); err != nil {
			return nil, fmt.Errorf("scan event rollup: %w", err)
		}
		key := day.Format("2006-01-02")
		i, ok := index[key]
		if !ok {
			index[key] = len(out)
			out = append(out, EventRollupDay{Day: day})
			i = len(out) - 1
		}
		switch typ {
		case "email.sent":
			out[i].Sent += count
		case "email.delivered":
			out[i].Delivered += count
		case "email.bounced":
			out[i].Bounced += count
		case "email.complained":
			out[i].Complained += count
		case "email.failed":
			out[i].Failed += count
		case "email.suppressed":
			out[i].Suppressed += count
		case "inbound.received":
			out[i].Received += count
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
