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

// StatsFilter narrows the aggregation. Domain is the exact sender domain
// (already lowercased by the handler); TagKey/TagValue is one exact tag pair.
type StatsFilter struct {
	Domain   string
	TagKey   string
	TagValue string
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

// statsSenderDomain extracts the domain from a stored From value, which keeps
// the sender exactly as sent ("Acme Billing <billing@mail.acme.test>" or a
// bare address). The angle form is anchored at the end so a display name
// containing "<...>" text cannot win over the real address.
const statsSenderDomain = `lower(substring(coalesce(nullif(substring(%s from '<([^<>]+)>[[:space:]]*$'), ''), %s) from '@([^@]+)$'))`

// EmailStats aggregates message outcomes from the immutable event log. Events
// are counted in the UTC bucket in which they occurred; repeated recipient-level
// events for one message count once because the unit is the email subject.
// A domain filter matches the sender domain of the email subject, and the
// envelope sender domain of the inbound subject for `received`; a tag filter
// matches the email subject's tags and excludes inbound events.
func (s *Store) EmailStats(ctx context.Context, projectID, rangeName string, filter StatsFilter, now time.Time) (Stats, error) {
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

	args := []any{bucketSeconds, projectID, start, end}
	where := `
		WHERE project_id = $2
		  AND created_at >= $3 AND created_at < $4
		  AND type IN ('email.sent', 'email.delivered', 'email.bounced', 'email.complained', 'email.failed', 'email.suppressed', 'inbound.received')`
	if filter.Domain != "" {
		args = append(args, filter.Domain)
		senderDomain := fmt.Sprintf(statsSenderDomain, "e.sender", "e.sender")
		where += fmt.Sprintf(`
		  AND (
			(events.subject_type = 'email' AND EXISTS (
				SELECT 1 FROM emails e WHERE e.id = events.subject_id AND e.project_id = $2
				  AND %s = lower($%d::text)
			))
			OR (events.subject_type = 'inbound' AND EXISTS (
				SELECT 1 FROM inbound_messages m WHERE m.id = events.subject_id AND m.project_id = $2
				  AND lower(substring(m.mail_from from '@([^@]+)$')) = lower($%d::text)
			))
		  )`, senderDomain, len(args), len(args))
	}
	if filter.TagKey != "" {
		args = append(args, filter.TagKey, filter.TagValue)
		where += fmt.Sprintf(`
		  AND events.subject_type = 'email' AND EXISTS (
			SELECT 1 FROM emails e WHERE e.id = events.subject_id AND e.project_id = $2
			  AND e.tags ->> $%d::text = $%d::text
		  )`, len(args)-1, len(args))
	}
	rows, err := s.db.Query(ctx, `
		SELECT (floor(extract(epoch from created_at) / $1) * $1)::bigint, type, count(DISTINCT subject_id)
		FROM events`+where+`
		GROUP BY 1, type`, args...)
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
