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
	Opened     int
	Clicked    int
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
	// Groups holds the per-key range breakdown when Filter.GroupBy is set,
	// sorted by key. It stays nil while no grouping is requested.
	Groups []StatsGroup
}

// StatsGroup is one group's range totals. Under tag grouping Received is
// always zero, mirroring the tag filter.
type StatsGroup struct {
	Key      string
	Totals   StatsCounts
	Received int
}

// StatsFilter narrows the aggregation. Domain is the exact sender domain
// (already lowercased by the handler); TagKey/TagValue is one exact tag pair.
// GroupBy is "" (no groups), "domain", "tag", "provider", "template" or "topic".
type StatsFilter struct {
	Domain   string
	TagKey   string
	TagValue string
	GroupBy  string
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
// matches the email subject's tags and excludes inbound events. GroupBy
// additionally breaks the range totals down per sender domain or tag pair
// (see statsGroups); buckets always stay ungrouped.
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

	// The bucket query keeps its bucket-seconds argument at $1, so the shared
	// WHERE starts numbering at $2 there; the group queries number from $1.
	where, filterArgs := statsWhere(projectID, start, end, filter, 2)
	args := append([]any{bucketSeconds}, filterArgs...)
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
		case "email.opened":
			out.Buckets[bucket].Opened += count
		case "email.clicked":
			out.Buckets[bucket].Clicked += count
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
		out.Totals.Opened += bucket.Opened
		out.Totals.Clicked += bucket.Clicked
	}
	if filter.GroupBy != "" {
		groupWhere, groupArgs := statsWhere(projectID, start, end, filter, 1)
		groups, err := s.statsGroups(ctx, groupWhere, groupArgs, filter.GroupBy)
		if err != nil {
			return Stats{}, err
		}
		out.Groups = groups
	}
	return out, nil
}

// statsWhere builds the range predicate shared by the bucket and group
// queries. base is the parameter index of the project id (2 for the bucket
// query, which holds bucket seconds at $1; 1 for the group queries).
// Columns stay qualified with `events.` because the group queries join
// emails and inbound_messages, where the bare names would be ambiguous.
func statsWhere(projectID string, start, end time.Time, filter StatsFilter, base int) (string, []any) {
	args := []any{projectID, start, end}
	where := fmt.Sprintf(`
		WHERE events.project_id = $%d
		  AND events.created_at >= $%d AND events.created_at < $%d
		  AND events.type IN ('email.sent', 'email.delivered', 'email.bounced', 'email.complained', 'email.failed', 'email.suppressed', 'email.opened', 'email.clicked', 'inbound.received')
		  AND NOT (events.type IN ('email.opened', 'email.clicked') AND coalesce(events.data->>'bot', 'false') = 'true')
		  AND NOT (
			events.subject_type = 'email'
			AND EXISTS (SELECT 1 FROM email_recipients r WHERE r.email_id = events.subject_id)
			AND NOT EXISTS (
				SELECT 1 FROM email_recipients r
				WHERE r.email_id = events.subject_id
				  AND lower(r.address) NOT LIKE '%%@simulator.amazonses.com'
			)
		  )`, base, base+1, base+2)
	if filter.Domain != "" {
		args = append(args, filter.Domain)
		senderDomain := fmt.Sprintf(statsSenderDomain, "e.sender", "e.sender")
		where += fmt.Sprintf(`
		  AND (
			(events.subject_type = 'email' AND EXISTS (
				SELECT 1 FROM emails e WHERE e.id = events.subject_id AND e.project_id = $%d
				  AND %s = lower($%d::text)
			))
			OR (events.subject_type = 'inbound' AND EXISTS (
				SELECT 1 FROM inbound_messages m WHERE m.id = events.subject_id AND m.project_id = $%d
				  AND lower(substring(m.mail_from from '@([^@]+)$')) = lower($%d::text)
			))
		  )`, base, senderDomain, base+len(args)-1, base, base+len(args)-1)
	}
	if filter.TagKey != "" {
		args = append(args, filter.TagKey, filter.TagValue)
		where += fmt.Sprintf(`
		  AND events.subject_type = 'email' AND EXISTS (
			SELECT 1 FROM emails e WHERE e.id = events.subject_id AND e.project_id = $%d
			  AND e.tags ->> $%d::text = $%d::text
		  )`, base, base+len(args)-2, base+len(args)-1)
	}
	return where, args
}

// statsGroups breaks the same aggregation down per group key over the whole
// range; buckets always stay ungrouped. Subjects whose key cannot be derived
// (a sender with no domain, an empty envelope sender) count in the totals
// but in no group. The query reuses the same WHERE as the bucket query,
// renumbered so its arguments start at $1 (see statsWhere).
func (s *Store) statsGroups(ctx context.Context, where string, args []any, groupBy string) ([]StatsGroup, error) {
	var query string
	switch groupBy {
	case "domain":
		senderDomain := fmt.Sprintf(statsSenderDomain, "e.sender", "e.sender")
		query = `
			SELECT grp.key, grp.typ, count(DISTINCT grp.subject_id)
			FROM (
				SELECT events.subject_id AS subject_id, events.type AS typ,
					CASE events.subject_type
						WHEN 'email' THEN ` + senderDomain + `
						WHEN 'inbound' THEN lower(substring(m.mail_from from '@([^@]+)$'))
					END AS key
				FROM events
				LEFT JOIN emails e ON events.subject_type = 'email' AND e.id = events.subject_id AND e.project_id = $1
				LEFT JOIN inbound_messages m ON events.subject_type = 'inbound' AND m.id = events.subject_id AND m.project_id = $1` + where + `
			) grp
			WHERE grp.key IS NOT NULL AND grp.key <> ''
			GROUP BY grp.key, grp.typ
			ORDER BY grp.key`
	case "tag":
		query = `
			SELECT pair.key, events.type, count(DISTINCT events.subject_id)
			FROM events
			JOIN emails e ON e.id = events.subject_id AND e.project_id = $1
			CROSS JOIN LATERAL (
				SELECT (t.key || '=' || t.value) AS key
				FROM jsonb_each_text(coalesce(e.tags, '{}'::jsonb)) AS t(key, value)
			) pair` + where + `
			GROUP BY pair.key, events.type
			ORDER BY pair.key`
	case "provider":
		// Email subjects only, like tag: an email's group is the provider
		// kind it was handed to (emails.provider, set on the first handoff
		// outcome). Never-handed emails (suppressed, test-mode, queued)
		// have a null provider and land in no group; received stays zero.
		query = `
			SELECT e.provider, events.type, count(DISTINCT events.subject_id)
			FROM events
			JOIN emails e ON e.id = events.subject_id AND e.project_id = $1` + where + `
			  AND e.provider IS NOT NULL AND e.provider <> ''
			GROUP BY e.provider, events.type
			ORDER BY e.provider`
	case "template", "topic":
		// Email subjects only, like provider: group is the template/topic the
		// send used (name when it still exists, else the stored id); sends
		// without one land in no group; received stays zero.
		col, tbl := "template_id", "templates"
		if groupBy == "topic" {
			col, tbl = "topic_id", "topics"
		}
		key := fmt.Sprintf("coalesce((SELECT name FROM %s WHERE id = e.%s AND project_id = $1), e.%s)", tbl, col, col)
		query = `
			SELECT ` + key + `, events.type, count(DISTINCT events.subject_id)
			FROM events
			JOIN emails e ON e.id = events.subject_id AND e.project_id = $1` + where + `
			  AND e.` + col + ` IS NOT NULL AND e.` + col + ` <> ''
			GROUP BY 1, events.type
			ORDER BY 1`
	default:
		return nil, fmt.Errorf("unknown stats group_by %q", groupBy)
	}
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("aggregate stats groups: %w", err)
	}
	defer rows.Close()
	groups := []StatsGroup{}
	index := map[string]int{}
	for rows.Next() {
		var key, typ string
		var count int
		if err := rows.Scan(&key, &typ, &count); err != nil {
			return nil, fmt.Errorf("scan stats groups: %w", err)
		}
		i, present := index[key]
		if !present {
			index[key] = len(groups)
			i = len(groups)
			groups = append(groups, StatsGroup{Key: key})
		}
		if typ == "inbound.received" {
			groups[i].Received += count
			continue
		}
		switch typ {
		case "email.sent":
			groups[i].Totals.Sent += count
		case "email.delivered":
			groups[i].Totals.Delivered += count
		case "email.bounced":
			groups[i].Totals.Bounced += count
		case "email.complained":
			groups[i].Totals.Complained += count
		case "email.failed":
			groups[i].Totals.Failed += count
		case "email.suppressed":
			groups[i].Totals.Suppressed += count
		case "email.opened":
			groups[i].Totals.Opened += count
		case "email.clicked":
			groups[i].Totals.Clicked += count
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return groups, nil
}

// SMSRangeStats summarizes SMS volume in a stats window plus UTC-day usage.
type SMSRangeStats struct {
	Sent      int
	Delivered int
	Failed    int
	Segments  int
	TodaySent int
}

// VoiceRangeStats summarizes voice call volume in a stats window plus UTC-day usage.
type VoiceRangeStats struct {
	Dialed      int
	Completed   int
	Failed      int
	TodayDialed int
}

// OrgMonthlyUsage reports the project's organization monthly email limit
// (nil when unlimited or detached from an org) and current UTC-month live count.
type OrgMonthlyUsage struct {
	Limit *int
	Used  int
}

// Keep the estimate in sync with web/src/lib/sms-segments.ts. Extension
// characters take two septets, astral characters two UTF-16 code units.
const gsmBasic = "@£$¥èéùìòÇ\nØø\rÅåΔ_ΦΓΛΩΠΨΣΘΞÆæßÉ !\"#¤%&'()*+,-./0123456789:;<=>?¡ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÑÜ§¿abcdefghijklmnopqrstuvwxyzäöñüà"
const gsmExtended = "^{}\\[~]|€\f"

// ChannelSelection limits aggregation to authorized sections.
type ChannelSelection struct{ SMS, Voice, Limits bool }

// MultiChannelStats reads SMS, voice, and org monthly quota telemetry for GET /v1/stats.
func (s *Store) MultiChannelStats(ctx context.Context, projectID, rangeName string, now time.Time, include ChannelSelection) (SMSRangeStats, VoiceRangeStats, OrgMonthlyUsage, error) {
	var sms SMSRangeStats
	var voice VoiceRangeStats
	var quota OrgMonthlyUsage
	start, end, _, _, ok := statsWindow(rangeName, now)
	if !ok {
		return sms, voice, quota, fmt.Errorf("unknown stats range %q", rangeName)
	}
	var err error
	utcNow := now.UTC()
	dayStart := time.Date(utcNow.Year(), utcNow.Month(), utcNow.Day(), 0, 0, 0, 0, time.UTC)
	if include.SMS {
		err = s.db.QueryRow(ctx, `
		SELECT
			count(*) FILTER (WHERE sent_at IS NOT NULL),
			count(*) FILTER (WHERE status = 'delivered'),
			count(*) FILTER (WHERE status = 'failed'),
			coalesce(sum(CASE WHEN units = 0 THEN 0
				WHEN gsm THEN CASE WHEN units <= 160 THEN 1 ELSE (units + 152) / 153 END
				ELSE CASE WHEN units <= 70 THEN 1 ELSE (units + 66) / 67 END
			END) FILTER (WHERE sent_at IS NOT NULL), 0)
		FROM (
			SELECT status, sent_at, gsm,
				CASE WHEN gsm THEN char_length(body) + char_length(body) - char_length(translate(body, $5, ''))
				ELSE char_length(body) + char_length(regexp_replace(body, '[^\U00010000-\U0010FFFF]', '', 'g')) END AS units
			FROM (
				SELECT status, sent_at, body, translate(body, $4 || $5, '') = '' AS gsm
				FROM sms_messages
				WHERE project_id = $1 AND created_at >= $2 AND created_at < $3
			) AS encoded
		) AS measured`,
			projectID, start, end, gsmBasic, gsmExtended,
		).Scan(&sms.Sent, &sms.Delivered, &sms.Failed, &sms.Segments)
		if err != nil {
			return sms, voice, quota, fmt.Errorf("aggregate sms stats: %w", err)
		}
		if sms.TodaySent, err = s.CountSMSMessagesSince(ctx, projectID, dayStart); err != nil {
			return sms, voice, quota, err
		}
	}
	if include.Voice {
		err = s.db.QueryRow(ctx, `
		SELECT
			count(started_at),
			count(*) FILTER (WHERE status = 'completed'),
			count(*) FILTER (WHERE status IN ('failed', 'busy', 'no_answer'))
		FROM voice_calls
		WHERE project_id = $1 AND mode = 'live' AND created_at >= $2 AND created_at < $3`,
			projectID, start, end,
		).Scan(&voice.Dialed, &voice.Completed, &voice.Failed)
		if err != nil {
			return sms, voice, quota, fmt.Errorf("aggregate voice stats: %w", err)
		}
		if voice.TodayDialed, err = s.CountVoiceCallsDialedSince(ctx, projectID, dayStart); err != nil {
			return sms, voice, quota, err
		}
	}
	if include.Limits {
		quota, err = s.OrganizationUsage(ctx, projectID)
	}
	return sms, voice, quota, err
}
