package store

import (
	"context"
	"fmt"
	"time"
)

type StatsCounts struct {
	Sent       int
	Delivered  int
	Bounced    int
	Complained int
	Failed     int
	Suppressed int
}

type StatsBucket struct {
	Start time.Time
	StatsCounts
}

type Stats struct {
	Range    string
	Totals   StatsCounts
	Received int
	Buckets  []StatsBucket
}

func statsWindow(name string, now time.Time) (start, end time.Time, bucketSeconds int64, bucketCount int, ok bool) {
	now = now.UTC()
	switch name {
	case "24h":
		end = now.Truncate(time.Hour).Add(time.Hour)
		bucketSeconds, bucketCount = 3600, 24
	case "7d":
		midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		end = midnight.AddDate(0, 0, 1)
		bucketSeconds, bucketCount = 86400, 7
	case "30d":
		midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		end = midnight.AddDate(0, 0, 1)
		bucketSeconds, bucketCount = 86400, 30
	default:
		return time.Time{}, time.Time{}, 0, 0, false
	}
	start = end.Add(-time.Duration(bucketCount) * time.Duration(bucketSeconds) * time.Second)
	return start, end, bucketSeconds, bucketCount, true
}

// EmailStats aggregates message outcomes from the immutable event log. Events
// are counted in the UTC bucket in which they occurred; repeated recipient-level
// events for one message count once because the unit is the email subject.
func (s *Store) EmailStats(ctx context.Context, projectID, rangeName string, now time.Time) (Stats, error) {
	start, end, bucketSeconds, bucketCount, ok := statsWindow(rangeName, now)
	if !ok {
		return Stats{}, fmt.Errorf("unknown stats range %q", rangeName)
	}
	out := Stats{Range: rangeName, Buckets: make([]StatsBucket, 0, bucketCount)}
	index := map[int64]int{}
	for i := 0; i < bucketCount; i++ {
		startAt := start.Add(time.Duration(i) * time.Duration(bucketSeconds) * time.Second).UTC()
		index[startAt.Unix()] = i
		out.Buckets = append(out.Buckets, StatsBucket{Start: startAt})
	}

	rows, err := s.db.Query(ctx, `
		SELECT (floor(extract(epoch from created_at) / $1) * $1)::bigint, type, count(DISTINCT subject_id)
		FROM events
		WHERE project_id = $2
		  AND created_at >= $3 AND created_at < $4
		  AND type IN ('email.sent', 'email.delivered', 'email.bounced', 'email.complained', 'email.failed', 'email.suppressed', 'inbound.received')
		GROUP BY 1, type`, bucketSeconds, projectID, start, end)
	if err != nil {
		return Stats{}, fmt.Errorf("aggregate stats events: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var epoch int64
		var typ string
		var count int
		if err := rows.Scan(&epoch, &typ, &count); err != nil {
			return Stats{}, fmt.Errorf("scan stats aggregate: %w", err)
		}
		if typ == "inbound.received" {
			out.Received += count
			continue
		}
		bucket, present := index[epoch]
		if !present {
			continue
		}
		switch typ {
		case "email.sent":
			out.Buckets[bucket].Sent += count
		case "email.delivered":
			out.Buckets[bucket].Delivered += count
		case "email.bounced":
			out.Buckets[bucket].Bounced += count
		case "email.complained":
			out.Buckets[bucket].Complained += count
		case "email.failed":
			out.Buckets[bucket].Failed += count
		case "email.suppressed":
			out.Buckets[bucket].Suppressed += count
		}
	}
	if err := rows.Err(); err != nil {
		return Stats{}, err
	}
	for _, bucket := range out.Buckets {
		out.Totals.Sent += bucket.Sent
		out.Totals.Delivered += bucket.Delivered
		out.Totals.Bounced += bucket.Bounced
		out.Totals.Complained += bucket.Complained
		out.Totals.Failed += bucket.Failed
		out.Totals.Suppressed += bucket.Suppressed
	}
	return out, nil
}
