package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Retention is a project's body-retention windows in days. 0 means the
// sweeper may null bodies of any age (expires immediately on next run).
type Retention struct {
	ExpireAttachments bool `json:"expire_attachments"`
	InboundDays       int  `json:"inbound_days"`
	OutboundDays      int  `json:"outbound_days"`
}

var ErrInvalidRetention = errors.New("invalid retention")

func (s *Store) GetRetention(ctx context.Context, projectID string) (Retention, error) {
	var r Retention
	err := s.db.QueryRow(ctx, `SELECT retention_inbound_days, retention_outbound_days,expire_attachments FROM projects WHERE id = $1`, projectID).Scan(&r.InboundDays, &r.OutboundDays, &r.ExpireAttachments)
	if errors.Is(err, pgx.ErrNoRows) {
		return Retention{}, ErrNotFound
	}
	if err != nil {
		return Retention{}, fmt.Errorf("read retention: %w", err)
	}
	return r, nil
}

func (s *Store) SetRetention(ctx context.Context, projectID string, r Retention, actor EventActor) (Retention, error) {
	return s.PatchRetention(ctx, projectID, RetentionPatch{InboundDays: &r.InboundDays, OutboundDays: &r.OutboundDays, ExpireAttachments: &r.ExpireAttachments}, actor)
}

type RetentionPatch struct {
	InboundDays       *int  `json:"inbound_days"`
	OutboundDays      *int  `json:"outbound_days"`
	ExpireAttachments *bool `json:"expire_attachments"`
}

// PatchRetention preserves omitted fields even when two admins edit concurrently.
func (s *Store) PatchRetention(ctx context.Context, projectID string, r RetentionPatch, actor EventActor) (Retention, error) {
	for _, days := range []*int{r.InboundDays, r.OutboundDays} {
		if days != nil && (*days < 0 || *days > 36500) {
			return Retention{}, ErrInvalidRetention
		}
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Retention{}, fmt.Errorf("begin set retention: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var out Retention
	err = tx.QueryRow(ctx, `UPDATE projects SET
  retention_inbound_days=coalesce($2, retention_inbound_days),
  retention_outbound_days=coalesce($3, retention_outbound_days),
  expire_attachments=coalesce($4, expire_attachments)
  WHERE id=$1 RETURNING retention_inbound_days,retention_outbound_days,expire_attachments`,
		projectID, r.InboundDays, r.OutboundDays, r.ExpireAttachments).Scan(&out.InboundDays, &out.OutboundDays, &out.ExpireAttachments)
	if errors.Is(err, pgx.ErrNoRows) {
		return Retention{}, ErrNotFound
	}
	if err != nil {
		return Retention{}, fmt.Errorf("set retention: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "settings.retention_changed", "project", projectID, map[string]any{
		"inbound_days": out.InboundDays, "outbound_days": out.OutboundDays, "expire_attachments": out.ExpireAttachments,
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
	// The key lists and both body updates must see the same policy and
	// message state. Never delete an object before its pointer commits.
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return res, err
	}
	defer tx.Rollback(ctx)
	var keys []string
	if s.blobs != nil {
		rows, err := tx.Query(ctx, `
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
	tag, err := tx.Exec(ctx, `
		UPDATE inbound_messages m SET raw = NULL, blob_key = NULL FROM projects p
		WHERE p.id = m.project_id AND (m.raw IS NOT NULL OR m.blob_key IS NOT NULL)
		  AND m.received_at < now() - make_interval(days => p.retention_inbound_days)`)
	if err != nil {
		return res, fmt.Errorf("sweep inbound raw: %w", err)
	}
	res.InboundNulled = tag.RowsAffected()
	var attKeys []string
	if s.blobs != nil {
		rows, err := tx.Query(ctx, `
			SELECT a.content_key FROM email_attachments a
			JOIN emails e ON e.id = a.email_id
			JOIN projects p ON p.id = e.project_id
			WHERE p.expire_attachments AND a.content_key IS NOT NULL
			  AND e.status NOT IN ('scheduled', 'queued', 'sending')
			  AND e.created_at < now() - make_interval(days => p.retention_outbound_days)`)
		if err != nil {
			return res, fmt.Errorf("list expired attachment objects: %w", err)
		}
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err != nil {
				rows.Close()
				return res, fmt.Errorf("list expired attachment objects: %w", err)
			}
			attKeys = append(attKeys, key)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return res, err
		}
		rows.Close()
	}
	if _, err := tx.Exec(ctx, `
		UPDATE email_attachments a SET content = NULL, content_key = NULL
		FROM emails e JOIN projects p ON p.id = e.project_id
		WHERE p.expire_attachments AND a.email_id = e.id AND (a.content IS NOT NULL OR a.content_key IS NOT NULL)
		  AND e.status NOT IN ('scheduled', 'queued', 'sending')
		  AND e.created_at < now() - make_interval(days => p.retention_outbound_days)`); err != nil {
		return res, fmt.Errorf("sweep outbound attachments: %w", err)
	}
	tag, err = tx.Exec(ctx, `
		UPDATE emails e SET html = NULL, text = NULL, raw_mime = NULL, updated_at = now() FROM projects p
		WHERE p.id = e.project_id AND (e.html IS NOT NULL OR e.text IS NOT NULL OR e.raw_mime IS NOT NULL)
		  AND e.status NOT IN ('scheduled', 'queued', 'sending')
		  AND e.created_at < now() - make_interval(days => p.retention_outbound_days)`)
	if err != nil {
		return res, fmt.Errorf("sweep outbound bodies: %w", err)
	}
	res.OutboundNulled = tag.RowsAffected()
	if err := tx.Commit(ctx); err != nil {
		return SweepResult{}, fmt.Errorf("commit retention sweep: %w", err)
	}
	s.deleteExpiredBlobs(ctx, append(keys, attKeys...))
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
const (
	sweepBlobDeleteConcurrency = 8
	sweepBlobDeleteTimeout     = 30 * time.Second
)

func (s *Store) deleteExpiredBlobs(ctx context.Context, keys []string) {
	if len(keys) == 0 {
		return
	}
	// WithoutCancel, as before: the DB pointers are already nulled, so
	// cancelling mid-sweep must not strand the remaining objects. Each
	// object delete still gets a hard deadline so a hung object store
	// cannot hold the cluster-wide advisory lock forever.
	ctx = context.WithoutCancel(ctx)
	workers := sweepBlobDeleteConcurrency
	if len(keys) < workers {
		workers = len(keys)
	}
	ch := make(chan string)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for key := range ch {
				dctx, cancel := context.WithTimeout(ctx, sweepBlobDeleteTimeout)
				_ = s.blobs.Delete(dctx, key)
				cancel()
			}
		}()
	}
	for _, key := range keys {
		ch <- key
	}
	close(ch)
	wg.Wait()
}
