package store

import (
	"context"
	"fmt"
)

// QueueMetric is one channel's pending-work snapshot: how many rows are
// waiting for a worker and how long the oldest of them has been waiting
// (seconds since its created_at; 0 when the queue is empty).
type QueueMetric struct {
	Channel          string
	Depth            int64
	OldestAgeSeconds float64
}

// queueChannels is the bounded label set QueueMetrics always reports,
// even when a channel is empty, so scrapes see a stable series set.
var queueChannels = []string{"email", "webhook", "sms", "push", "voice"}

// QueueMetrics returns depth and oldest-age per channel. A nil pool
// (tests that build a Store around no database) reports zeroes rather
// than panicking, matching PoolStat.
func (s *Store) QueueMetrics(ctx context.Context) ([]QueueMetric, error) {
	out := make([]QueueMetric, len(queueChannels))
	for i, ch := range queueChannels {
		out[i].Channel = ch
	}
	if s == nil || s.db == nil {
		return out, nil
	}
	rows, err := s.db.Query(ctx, `
		SELECT channel, count(*), COALESCE(MAX(age), 0)
		FROM (
			SELECT 'email' AS channel, EXTRACT(EPOCH FROM (now() - created_at)) AS age
				FROM emails WHERE status IN ('scheduled', 'queued', 'sending')
			UNION ALL
			SELECT 'webhook', EXTRACT(EPOCH FROM (now() - created_at))
				FROM webhook_deliveries WHERE status IN ('pending', 'retrying')
			UNION ALL
			SELECT 'sms', EXTRACT(EPOCH FROM (now() - created_at))
				FROM sms_messages WHERE status IN ('queued', 'sending')
			UNION ALL
			SELECT 'push', EXTRACT(EPOCH FROM (now() - created_at))
				FROM push_messages WHERE status IN ('queued', 'sending')
			UNION ALL
			SELECT 'voice', EXTRACT(EPOCH FROM (now() - created_at))
				FROM voice_calls WHERE mode = 'live' AND status IN ('scheduled', 'queued', 'dialing')
		) pending
		GROUP BY channel`)
	if err != nil {
		return nil, fmt.Errorf("queue metrics: %w", err)
	}
	defer rows.Close()
	byChannel := map[string]int{}
	for i, m := range out {
		byChannel[m.Channel] = i
	}
	for rows.Next() {
		var m QueueMetric
		if err := rows.Scan(&m.Channel, &m.Depth, &m.OldestAgeSeconds); err != nil {
			return nil, fmt.Errorf("queue metrics: %w", err)
		}
		if i, ok := byChannel[m.Channel]; ok {
			out[i] = m
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("queue metrics: %w", err)
	}
	return out, nil
}

// PoolStat is a snapshot of the pgx connection pool, for the Prometheus
// gauges on /metrics.
type PoolStat struct {
	TotalConns        int32
	IdleConns         int32
	AcquiredConns     int32
	MaxConns          int32
	EmptyAcquireCount int64
}

// PoolStat returns the pool snapshot, zeroes when no pool is attached.
func (s *Store) PoolStat() PoolStat {
	if s == nil || s.db == nil {
		return PoolStat{}
	}
	st := s.db.Stat()
	return PoolStat{
		TotalConns:        st.TotalConns(),
		IdleConns:         st.IdleConns(),
		AcquiredConns:     st.AcquiredConns(),
		MaxConns:          st.MaxConns(),
		EmptyAcquireCount: st.EmptyAcquireCount(),
	}
}
