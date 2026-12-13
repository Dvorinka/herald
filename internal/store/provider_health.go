package store

import (
	"context"
	"fmt"
	"time"
)

// ProviderHealth is one provider row's health as read by
// GET /v1/providers/health: the worker-persisted streak/cooldown facts
// plus the trailing-24h event counts documented on the operation. The
// status itself (healthy/degraded/cooldown) is derived by the handler
// from CooldownUntil and ConsecutiveFailures against its clock.
type ProviderHealth struct {
	ProviderID          string
	Name                string
	Type                string
	ConsecutiveFailures int
	CooldownUntil       *time.Time
	LastSuccessAt       *time.Time
	LastFailureAt       *time.Time
	Sends24h            int64
	Successes24h        int64
	Failures24h         int64
}

// attributedTo is the provider_id named by the latest handoff attempt
// (email.suppression_checked, the one event written before every real
// Send to a provider row) preceding outcome event e for the same email.
// email.sent/failed/queued carry only the provider type, so this is how
// a terminal outcome is attributed to a row; an outcome with no
// preceding attempt (queued at acceptance, domain-disabled failures)
// attributes to nobody and is counted nowhere.
const attributedTo = `(SELECT sc.data->>'provider_id' FROM events sc
	WHERE sc.project_id = e.project_id AND sc.subject_type = 'email' AND sc.subject_id = e.subject_id
		AND sc.type = 'email.suppression_checked' AND sc.data->>'provider_id' IS NOT NULL
		AND sc.seq < e.seq
	ORDER BY sc.seq DESC LIMIT 1)`

// ListProviderHealth returns one health row per provider in the project,
// ordered by name, with trailing-24h counts from stored events.
func (s *Store) ListProviderHealth(ctx context.Context, projectID string) ([]ProviderHealth, error) {
	since := time.Now().Add(-24 * time.Hour)
	rows, err := s.db.Query(ctx, `
		SELECT p.id, p.name, p.type, p.consecutive_failures, p.cooldown_until,
			p.last_success_at, p.last_failure_at,
			(SELECT count(*) FROM events e
				WHERE e.project_id = p.project_id AND e.type = 'email.suppression_checked'
					AND e.data->>'provider_id' = p.id AND e.created_at >= $2),
			(SELECT count(*) FROM events e
				WHERE e.project_id = p.project_id AND e.type = 'email.sent'
					AND e.created_at >= $2 AND `+attributedTo+` = p.id),
			(SELECT count(*) FROM events e
				WHERE e.project_id = p.project_id AND e.created_at >= $2 AND (
					(e.type = 'email.failover' AND e.data->>'provider_id' = p.id
						AND e.data->>'outcome' = 'transient_failure')
					OR (e.type IN ('email.failed', 'email.queued') AND `+attributedTo+` = p.id)))
		FROM providers p
		WHERE p.project_id = $1
		ORDER BY p.name`, projectID, since)
	if err != nil {
		return nil, fmt.Errorf("list provider health: %w", err)
	}
	defer rows.Close()
	out := []ProviderHealth{}
	for rows.Next() {
		var h ProviderHealth
		if err := rows.Scan(&h.ProviderID, &h.Name, &h.Type, &h.ConsecutiveFailures, &h.CooldownUntil,
			&h.LastSuccessAt, &h.LastFailureAt, &h.Sends24h, &h.Successes24h, &h.Failures24h); err != nil {
			return nil, fmt.Errorf("scan provider health: %w", err)
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list provider health: %w", err)
	}
	return out, nil
}

// RecordProviderFailure mirrors one transient handoff failure onto the
// provider row: the streak, its cooldown deadline when the worker's
// tracker has degraded the row (nil before the threshold), and
// last_failure_at. The worker's in-memory tracker stays authoritative
// for failover; this is the durable copy the API reads.
func (s *Store) RecordProviderFailure(ctx context.Context, projectID, providerID string, consecutiveFailures int, cooldownUntil *time.Time) error {
	tag, err := s.db.Exec(ctx, `
		UPDATE providers SET consecutive_failures = $3, cooldown_until = $4, last_failure_at = now()
		WHERE project_id = $1 AND id = $2`, projectID, providerID, consecutiveFailures, cooldownUntil)
	if err != nil {
		return fmt.Errorf("record provider failure: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// RecordProviderSuccess mirrors one accepted handoff: the streak and any
// cooldown clear, and last_success_at stamps.
func (s *Store) RecordProviderSuccess(ctx context.Context, projectID, providerID string) error {
	tag, err := s.db.Exec(ctx, `
		UPDATE providers SET consecutive_failures = 0, cooldown_until = NULL, last_success_at = now()
		WHERE project_id = $1 AND id = $2`, projectID, providerID)
	if err != nil {
		return fmt.Errorf("record provider success: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
