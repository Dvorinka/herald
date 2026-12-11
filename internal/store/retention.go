package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Retention is a project's body-retention windows in days. 0 means the
// sweeper may null bodies of any age (expires immediately on next run).
type Retention struct {
	InboundDays  int `json:"inbound_days"`
	OutboundDays int `json:"outbound_days"`
}

var ErrInvalidRetention = errors.New("invalid retention")

func (s *Store) GetRetention(ctx context.Context, projectID string) (Retention, error) {
	var r Retention
	err := s.db.QueryRow(ctx, `SELECT retention_inbound_days, retention_outbound_days FROM projects WHERE id = $1`, projectID).Scan(&r.InboundDays, &r.OutboundDays)
	if errors.Is(err, pgx.ErrNoRows) {
		return Retention{}, ErrNotFound
	}
	if err != nil {
		return Retention{}, fmt.Errorf("read retention: %w", err)
	}
	return r, nil
}

func (s *Store) SetRetention(ctx context.Context, projectID string, r Retention) (Retention, error) {
	if r.InboundDays < 0 || r.OutboundDays < 0 || r.InboundDays > 36500 || r.OutboundDays > 36500 {
		return Retention{}, ErrInvalidRetention
	}
	var out Retention
	err := s.db.QueryRow(ctx, `UPDATE projects SET retention_inbound_days = $2, retention_outbound_days = $3 WHERE id = $1 RETURNING retention_inbound_days, retention_outbound_days`, projectID, r.InboundDays, r.OutboundDays).Scan(&out.InboundDays, &out.OutboundDays)
	if errors.Is(err, pgx.ErrNoRows) {
		return Retention{}, ErrNotFound
	}
	if err != nil {
		return Retention{}, fmt.Errorf("set retention: %w", err)
	}
	return out, nil
}

type SweepResult struct {
	InboundNulled  int64
	OutboundNulled int64
}

// SweepRetentionOnce nulls raw inbound for messages older than each
// project's inbound window and html/text bodies for emails older than its
// outbound window. Metadata, hashes, headers, recipients and events stay;
// already-nulled rows are not counted again. Email rows still in flight
// (scheduled/queued/sending) are never nulled: the outbox needs the body.
func (s *Store) SweepRetentionOnce(ctx context.Context) (SweepResult, error) {
	var res SweepResult
	tag, err := s.db.Exec(ctx, `
		UPDATE inbound_messages m SET raw = NULL FROM projects p
		WHERE p.id = m.project_id AND m.raw IS NOT NULL
		  AND m.received_at < now() - make_interval(days => p.retention_inbound_days)`)
	if err != nil {
		return res, fmt.Errorf("sweep inbound raw: %w", err)
	}
	res.InboundNulled = tag.RowsAffected()
	tag, err = s.db.Exec(ctx, `
		UPDATE emails e SET html = NULL, text = NULL, updated_at = now() FROM projects p
		WHERE p.id = e.project_id AND (e.html IS NOT NULL OR e.text IS NOT NULL)
		  AND e.status NOT IN ('scheduled', 'queued', 'sending')
		  AND e.created_at < now() - make_interval(days => p.retention_outbound_days)`)
	if err != nil {
		return res, fmt.Errorf("sweep outbound bodies: %w", err)
	}
	res.OutboundNulled = tag.RowsAffected()
	return res, nil
}
