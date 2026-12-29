package store

import (
	"context"
	"fmt"
	"time"
)

type InsightPoint struct {
	Start     time.Time `json:"start"`
	Delivered int       `json:"delivered"`
	Opened    int       `json:"opened"`
	Clicked   int       `json:"clicked"`
}

type InsightLink struct {
	URL          string `json:"url"`
	Clicks       int    `json:"clicks"`
	UniqueClicks int    `json:"unique_clicks"`
}

// InsightDomain is one mailbox provider's share of a broadcast.
type InsightDomain struct {
	Domain     string `json:"domain"`
	Sent       int    `json:"sent"`
	Delivered  int    `json:"delivered"`
	Bounced    int    `json:"bounced"`
	Complained int    `json:"complained"`
	Opened     int    `json:"opened"`
}

type InsightSkipped struct {
	Reason string `json:"reason"` // suppressed | unsubscribed | frequency_cap | render_failed
	Count  int    `json:"count"`
}

type BroadcastInsights struct {
	Bucket        string           `json:"bucket"` // hour | day
	Timeline      []InsightPoint   `json:"timeline"`
	Links         []InsightLink    `json:"links"`
	Domains       []InsightDomain  `json:"domains"`
	Skipped       []InsightSkipped `json:"skipped"`
	BotEvents     int              `json:"bot_events"`
	TrackingReady bool             `json:"tracking_enabled"`
}

const (
	insightLinks   = 20
	insightDomains = 10
	insightBuckets = 60
)

// BroadcastInsights breaks one broadcast's engagement down by time, link and
// mailbox provider. The caller has already checked the broadcast is in the
// project. Automated opens and clicks are counted apart in BotEvents.
func (s *Store) BroadcastInsights(ctx context.Context, b Broadcast) (BroadcastInsights, error) {
	out := BroadcastInsights{Bucket: "hour", Timeline: []InsightPoint{}, Links: []InsightLink{}, Domains: []InsightDomain{}, Skipped: []InsightSkipped{}}
	var err error
	if out.TrackingReady, err = s.TrackingEnabled(ctx, b.ProjectID); err != nil {
		return out, err
	}

	const ledger = `FROM broadcast_sends bs JOIN events ev ON ev.subject_id = bs.email_id
		WHERE bs.broadcast_id = $1 AND ev.created_at >= $2`
	const human = ` AND coalesce(ev.data->>'bot', 'false') <> 'true'`

	var first, last *time.Time
	if err := s.db.QueryRow(ctx, `
		SELECT min(ev.created_at), max(ev.created_at),
			count(*) FILTER (WHERE ev.type IN ('email.opened', 'email.clicked') AND ev.data->>'bot' = 'true') `+ledger+`
			AND ev.type IN ('email.delivered', 'email.opened', 'email.clicked')`, b.ID, b.CreatedAt).Scan(&first, &last, &out.BotEvents); err != nil {
		return out, fmt.Errorf("broadcast insight range: %w", err)
	}
	if first != nil && last.Sub(*first) > insightBuckets*time.Hour {
		out.Bucket = "day"
	}
	rows, err := s.db.Query(ctx, `
		SELECT date_trunc($3, ev.created_at, 'UTC') AS start,
			count(DISTINCT ev.subject_id) FILTER (WHERE ev.type = 'email.delivered'),
			count(*) FILTER (WHERE ev.type = 'email.opened'), count(*) FILTER (WHERE ev.type = 'email.clicked') `+ledger+human+`
			AND ev.type IN ('email.delivered', 'email.opened', 'email.clicked')
		GROUP BY 1 ORDER BY 1 LIMIT `+fmt.Sprint(insightBuckets+1), b.ID, b.CreatedAt, out.Bucket)
	if err != nil {
		return out, fmt.Errorf("broadcast timeline: %w", err)
	}
	for rows.Next() {
		var p InsightPoint
		if err := rows.Scan(&p.Start, &p.Delivered, &p.Opened, &p.Clicked); err != nil {
			rows.Close()
			return out, fmt.Errorf("scan broadcast timeline: %w", err)
		}
		out.Timeline = append(out.Timeline, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}

	rows, err = s.db.Query(ctx, `
		SELECT ev.data->>'url', count(*), count(DISTINCT ev.subject_id) `+ledger+human+`
			AND ev.type = 'email.clicked' AND ev.data->>'url' <> ''
		GROUP BY 1 ORDER BY 3 DESC, 2 DESC, 1 LIMIT `+fmt.Sprint(insightLinks), b.ID, b.CreatedAt)
	if err != nil {
		return out, fmt.Errorf("broadcast links: %w", err)
	}
	for rows.Next() {
		var l InsightLink
		if err := rows.Scan(&l.URL, &l.Clicks, &l.UniqueClicks); err != nil {
			rows.Close()
			return out, fmt.Errorf("scan broadcast link: %w", err)
		}
		out.Links = append(out.Links, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}

	rows, err = s.db.Query(ctx, `
		SELECT split_part(r.address, '@', 2),
			count(*) FILTER (WHERE e.status IN ('sent', 'delivered', 'bounced', 'complained')),
			count(*) FILTER (WHERE e.status = 'delivered'), count(*) FILTER (WHERE e.status = 'bounced'),
			count(*) FILTER (WHERE e.status = 'complained'),
			count(*) FILTER (WHERE EXISTS (SELECT 1 FROM events ev WHERE ev.subject_id = e.id AND ev.type = 'email.opened'
				AND ev.created_at >= $2`+human+`))
		FROM broadcast_sends bs JOIN emails e ON e.id = bs.email_id
			JOIN email_recipients r ON r.email_id = e.id AND r.kind = 'to'
		WHERE bs.broadcast_id = $1
		GROUP BY 1 ORDER BY 2 DESC, count(*) DESC, 1 LIMIT `+fmt.Sprint(insightDomains), b.ID, b.CreatedAt)
	if err != nil {
		return out, fmt.Errorf("broadcast domains: %w", err)
	}
	for rows.Next() {
		var d InsightDomain
		if err := rows.Scan(&d.Domain, &d.Sent, &d.Delivered, &d.Bounced, &d.Complained, &d.Opened); err != nil {
			rows.Close()
			return out, fmt.Errorf("scan broadcast domain: %w", err)
		}
		out.Domains = append(out.Domains, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}

	rows, err = s.db.Query(ctx, `
		SELECT CASE WHEN status = 'failed' THEN 'render_failed' WHEN detail = '`+skipUnsubscribed+`' THEN 'unsubscribed'
			WHEN detail = '`+skipFrequencyCap+`' THEN 'frequency_cap' ELSE 'suppressed' END, count(*)
		FROM broadcast_sends WHERE broadcast_id = $1 AND status IN ('suppressed', 'failed')
		GROUP BY 1 ORDER BY 2 DESC, 1`, b.ID)
	if err != nil {
		return out, fmt.Errorf("broadcast skips: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var k InsightSkipped
		if err := rows.Scan(&k.Reason, &k.Count); err != nil {
			return out, fmt.Errorf("scan broadcast skip: %w", err)
		}
		out.Skipped = append(out.Skipped, k)
	}
	return out, rows.Err()
}
