package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
)

// CostEntry is one manually entered recurring monthly cost in a project.
type CostEntry struct {
	ID        string
	ProjectID string
	Label     string
	Category  string
	AmountUSD float64
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (s *Store) ListCostEntries(ctx context.Context, projectID string) ([]CostEntry, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id, project_id, label, category, amount_usd::float8, created_at, updated_at
		FROM cost_entries
		WHERE project_id = $1
		ORDER BY created_at, id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list cost entries: %w", err)
	}
	defer rows.Close()
	out := []CostEntry{}
	for rows.Next() {
		var e CostEntry
		if err := rows.Scan(&e.ID, &e.ProjectID, &e.Label, &e.Category, &e.AmountUSD, &e.CreatedAt, &e.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan cost entry: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) CreateCostEntry(ctx context.Context, projectID, label, category string, amountUSD float64) (CostEntry, error) {
	e := CostEntry{
		ID:        id.New("cst"),
		ProjectID: projectID,
		Label:     label,
		Category:  category,
		AmountUSD: amountUSD,
	}
	err := s.db.QueryRow(ctx, `
		INSERT INTO cost_entries (id, project_id, label, category, amount_usd)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING created_at, updated_at`, e.ID, projectID, label, category, amountUSD).
		Scan(&e.CreatedAt, &e.UpdatedAt)
	if err != nil {
		return CostEntry{}, fmt.Errorf("create cost entry: %w", err)
	}
	return e, nil
}

func (s *Store) UpdateCostEntry(ctx context.Context, projectID, entryID, label, category string, amountUSD float64) (CostEntry, error) {
	var e CostEntry
	err := s.db.QueryRow(ctx, `
		UPDATE cost_entries
		SET label = $3, category = $4, amount_usd = $5, updated_at = now()
		WHERE project_id = $1 AND id = $2
		RETURNING id, project_id, label, category, amount_usd::float8, created_at, updated_at`,
		projectID, entryID, label, category, amountUSD).
		Scan(&e.ID, &e.ProjectID, &e.Label, &e.Category, &e.AmountUSD, &e.CreatedAt, &e.UpdatedAt)
	if err == pgx.ErrNoRows {
		return CostEntry{}, ErrNotFound
	}
	if err != nil {
		return CostEntry{}, fmt.Errorf("update cost entry: %w", err)
	}
	return e, nil
}

func (s *Store) DeleteCostEntry(ctx context.Context, projectID, entryID string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM cost_entries WHERE project_id = $1 AND id = $2`, projectID, entryID)
	if err != nil {
		return fmt.Errorf("delete cost entry: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SMSUsageCounts is one SMS group's or bucket's provider-hooked volume.
type SMSUsageCounts struct {
	Messages  int
	Delivered int
}

type SMSUsageBucket struct {
	Start time.Time
	SMSUsageCounts
}

type SMSUsageGroup struct {
	Key string
	SMSUsageCounts
}

type SMSUsage struct {
	Range   string
	Totals  SMSUsageCounts
	Buckets []SMSUsageBucket
	Groups  []SMSUsageGroup
}

// SMSStats aggregates SMS messages handed to a provider (sent, delivered or
// failed) in the same UTC buckets as EmailStats. Grouping is always by sender
// kind so the Costs screen can multiply each kind by its editable rate.
func (s *Store) SMSStats(ctx context.Context, projectID, rangeName string, now time.Time) (SMSUsage, error) {
	start, end, bucketSeconds, bucketCount, ok := statsWindow(rangeName, now)
	if !ok {
		return SMSUsage{}, fmt.Errorf("unknown stats range %q", rangeName)
	}
	out := SMSUsage{Range: rangeName, Buckets: make([]SMSUsageBucket, 0, bucketCount)}
	index := map[int64]int{}
	for i := 0; i < bucketCount; i++ {
		startAt := start.Add(time.Duration(i) * time.Duration(bucketSeconds) * time.Second).UTC()
		index[startAt.Unix()] = i
		out.Buckets = append(out.Buckets, SMSUsageBucket{Start: startAt})
	}
	rows, err := s.db.Query(ctx, `
		SELECT (floor(extract(epoch from m.created_at) / $1) * $1)::bigint,
		       count(*), count(*) FILTER (WHERE m.status = 'delivered')
		FROM sms_messages m
		WHERE m.project_id = $2 AND m.created_at >= $3 AND m.created_at < $4
		  AND m.status IN ('sent', 'delivered', 'failed')
		GROUP BY 1`, bucketSeconds, projectID, start, end)
	if err != nil {
		return SMSUsage{}, fmt.Errorf("aggregate sms stats: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var epoch int64
		var messages, delivered int
		if err := rows.Scan(&epoch, &messages, &delivered); err != nil {
			return SMSUsage{}, fmt.Errorf("scan sms stats bucket: %w", err)
		}
		if bucket, present := index[epoch]; present {
			out.Buckets[bucket].Messages += messages
			out.Buckets[bucket].Delivered += delivered
		}
	}
	if err := rows.Err(); err != nil {
		return SMSUsage{}, err
	}
	rows.Close()
	for _, b := range out.Buckets {
		out.Totals.Messages += b.Messages
		out.Totals.Delivered += b.Delivered
	}

	groups, err := s.db.Query(ctx, `
		SELECT coalesce(snd.kind, 'unknown'), count(*), count(*) FILTER (WHERE m.status = 'delivered')
		FROM sms_messages m
		LEFT JOIN sms_senders snd ON snd.id = m.sender_id
		WHERE m.project_id = $1 AND m.created_at >= $2 AND m.created_at < $3
		  AND m.status IN ('sent', 'delivered', 'failed')
		GROUP BY 1
		ORDER BY 1`, projectID, start, end)
	if err != nil {
		return SMSUsage{}, fmt.Errorf("aggregate sms stats groups: %w", err)
	}
	defer groups.Close()
	out.Groups = []SMSUsageGroup{}
	for groups.Next() {
		var g SMSUsageGroup
		if err := groups.Scan(&g.Key, &g.Messages, &g.Delivered); err != nil {
			return SMSUsage{}, fmt.Errorf("scan sms stats group: %w", err)
		}
		out.Groups = append(out.Groups, g)
	}
	if err := groups.Err(); err != nil {
		return SMSUsage{}, err
	}
	return out, nil
}
