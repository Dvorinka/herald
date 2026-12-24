package store

import (
	"context"
	"errors"
	"fmt"
	"sync"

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

func (s *Store) SetRetention(ctx context.Context, projectID string, r Retention, actor EventActor) (Retention, error) {
	if r.InboundDays < 0 || r.OutboundDays < 0 || r.InboundDays > 36500 || r.OutboundDays > 36500 {
		return Retention{}, ErrInvalidRetention
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Retention{}, fmt.Errorf("begin set retention: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var out Retention
	err = tx.QueryRow(ctx, `UPDATE projects SET retention_inbound_days = $2, retention_outbound_days = $3 WHERE id = $1 RETURNING retention_inbound_days, retention_outbound_days`, projectID, r.InboundDays, r.OutboundDays).Scan(&out.InboundDays, &out.OutboundDays)
	if errors.Is(err, pgx.ErrNoRows) {
		return Retention{}, ErrNotFound
	}
	if err != nil {
		return Retention{}, fmt.Errorf("set retention: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "settings.retention_changed", "project", projectID, map[string]any{
		"inbound_days": out.InboundDays, "outbound_days": out.OutboundDays,
	}, actor); err != nil {
		return Retention{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Retention{}, fmt.Errorf("commit set retention: %w", err)
	}
	return out, nil
}

type SweepResult struct {
	InboundNulled           int64
	OutboundNulled          int64
	HealthChecksDeleted     int64
	IdempotencyKeysDeleted  int64
	ExpiredAddressesDeleted int64
}

// domainHealthCheckMaxAge bounds domain health history: one snapshot per
// domain per daily run, so 180 days keeps roughly six months of trend per
// domain without a project-configurable window nobody asked to tune.
const domainHealthCheckMaxAge = "180 days"

// SweepRetentionOnce nulls raw inbound for messages older than each
// project's inbound window and html/text bodies for emails older than its
// outbound window. Metadata, hashes, headers, recipients and events stay;
// already-nulled rows are not counted again. Email rows still in flight
// (scheduled/queued/sending) are never nulled: the outbox needs the body.
// In object-storage mode an inbound body lives behind blob_key with raw
// already NULL; expired rows null the pointer too and the objects are
// deleted once the rows are gone, so storage does not outlive retention.
func (s *Store) SweepRetentionOnce(ctx context.Context) (SweepResult, error) {
	var res SweepResult
	var keys []string
	if s.blobs != nil {
		rows, err := s.db.Query(ctx, `
			SELECT m.blob_key FROM inbound_messages m JOIN projects p ON p.id = m.project_id
			WHERE m.blob_key IS NOT NULL
			  AND m.received_at < now() - make_interval(days => p.retention_inbound_days)`)
		if err != nil {
			return res, fmt.Errorf("list expired inbound objects: %w", err)
		}
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err != nil {
				rows.Close()
				return res, fmt.Errorf("list expired inbound objects: %w", err)
			}
			keys = append(keys, key)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return res, err
		}
		rows.Close()
	}
	tag, err := s.db.Exec(ctx, `
		UPDATE inbound_messages m SET raw = NULL, blob_key = NULL FROM projects p
		WHERE p.id = m.project_id AND (m.raw IS NOT NULL OR m.blob_key IS NOT NULL)
		  AND m.received_at < now() - make_interval(days => p.retention_inbound_days)`)
	if err != nil {
		return res, fmt.Errorf("sweep inbound raw: %w", err)
	}
	res.InboundNulled = tag.RowsAffected()
	// Best-effort, like the create rollback cleanup: the pointers are
	// already gone, so a failed object delete must not fail the sweep.
	// Deletes are independent object-store round trips, so run them with
	// bounded concurrency: a first sweep after enabling object storage
	// can expire thousands of keys, and one RTT at a time would hold the
	// nightly pass (and its advisory lock) open for hours.
	s.deleteExpiredBlobs(ctx, keys)
	tag, err = s.db.Exec(ctx, `
		UPDATE emails e SET html = NULL, text = NULL, raw_mime = NULL, updated_at = now() FROM projects p
		WHERE p.id = e.project_id AND (e.html IS NOT NULL OR e.text IS NOT NULL OR e.raw_mime IS NOT NULL)
		  AND e.status NOT IN ('scheduled', 'queued', 'sending')
		  AND e.created_at < now() - make_interval(days => p.retention_outbound_days)`)
	if err != nil {
		return res, fmt.Errorf("sweep outbound bodies: %w", err)
	}
	res.OutboundNulled = tag.RowsAffected()
	tag, err = s.db.Exec(ctx, `DELETE FROM domain_health_checks WHERE checked_at < now() - interval '`+domainHealthCheckMaxAge+`'`)
	if err != nil {
		return res, fmt.Errorf("sweep domain health checks: %w", err)
	}
	res.HealthChecksDeleted = tag.RowsAffected()
	// Expired idempotency keys are dead weight once the send path stops
	// sweeping the whole project per keyed send (it now deletes only the
	// one key it looked up); the expires_at index keeps this cheap.
	tag, err = s.db.Exec(ctx, `DELETE FROM idempotency_keys WHERE expires_at <= now()`)
	if err != nil {
		return res, fmt.Errorf("sweep idempotency keys: %w", err)
	}
	res.IdempotencyKeysDeleted = tag.RowsAffected()
	tag, err = s.db.Exec(ctx, `DELETE FROM inbound_addresses WHERE expires_at IS NOT NULL AND expires_at <= now()`)
	if err != nil {
		return res, fmt.Errorf("sweep expired inbound addresses: %w", err)
	}
	res.ExpiredAddressesDeleted = tag.RowsAffected()
	return res, nil
}

// sweepBlobDeleteConcurrency bounds parallel expired-object deletes.
const sweepBlobDeleteConcurrency = 8

func (s *Store) deleteExpiredBlobs(ctx context.Context, keys []string) {
	if len(keys) == 0 {
		return
	}
	// WithoutCancel, as before: the DB pointers are already nulled, so
	// cancelling mid-sweep must not strand the remaining objects.
	ctx = context.WithoutCancel(ctx)
	sem := make(chan struct{}, sweepBlobDeleteConcurrency)
	var wg sync.WaitGroup
	for _, key := range keys {
		wg.Add(1)
		go func(key string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			_ = s.blobs.Delete(ctx, key)
		}(key)
	}
	wg.Wait()
}
