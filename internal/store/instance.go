package store

import (
	"context"
	"fmt"
)

// QueueDue counts one project's due background work and how long its oldest
// job has waited. Due means a worker could claim it right now, mirroring the
// claim queries: queued emails/SMS/push/voice calls whose next attempt is due,
// scheduled rows whose time arrived, and pending/retrying webhook deliveries
// that are due. Future-scheduled sends and backoff waits are not queue depth.
// The age is measured from the job's creation, clamped at zero; it is 0 when
// nothing is due.
func (s *Store) QueueDue(ctx context.Context, projectID string) (depth int, oldestSeconds int64, err error) {
	err = s.db.QueryRow(ctx, `
		WITH due AS (
			SELECT created_at FROM emails
			WHERE project_id = $1
			  AND ((status = 'queued' AND next_attempt_at <= now())
			   OR (status = 'scheduled' AND scheduled_at <= now()))
			UNION ALL
			SELECT created_at FROM webhook_deliveries
			WHERE project_id = $1
			  AND status IN ('pending', 'retrying')
			  AND next_attempt_at <= now()
			UNION ALL
			SELECT created_at FROM sms_messages
			WHERE project_id = $1
			  AND ((status = 'queued' AND next_attempt_at <= now())
			   OR (status = 'scheduled' AND scheduled_at <= now()))
			UNION ALL
			SELECT created_at FROM push_messages
			WHERE project_id = $1
			  AND status = 'queued' AND next_attempt_at <= now()
			UNION ALL
			SELECT created_at FROM voice_calls
			WHERE project_id = $1 AND mode = 'live'
			  AND ((status = 'queued' AND next_attempt_at <= now())
			   OR (status = 'scheduled' AND scheduled_at <= now()))
		)
		SELECT count(*),
		       COALESCE(floor(extract(epoch FROM (now() - min(created_at))))::bigint, 0)
		FROM due`, projectID).Scan(&depth, &oldestSeconds)
	if err != nil {
		return 0, 0, fmt.Errorf("read due queue: %w", err)
	}
	if oldestSeconds < 0 {
		oldestSeconds = 0
	}
	return depth, oldestSeconds, nil
}
