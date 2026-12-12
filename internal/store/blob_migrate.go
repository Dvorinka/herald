package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/blobstore"
)

// BlobMigrateResult counts bodies moved (or, in dry-run, movable) in one
// storage-migration direction: bytea to objects for MigrateBlobs, objects
// back to bytea for RestoreBlobs. Skipped counts rows left where they were
// because their bytes failed verification (or the object is missing); they
// stay readable in their current home and can be re-run after inspection.
type BlobMigrateResult struct {
	Inbound     int
	Attachments int
	Skipped     int
}

// MigrateBlobs moves every bytea body to bs: inbound raw MIME (verified
// against the row's sha256) and attachment contents (verified against
// size_bytes). Each row is Put first, then pointed at the object and nulled
// in one UPDATE, so a crash mid-run leaves at worst an orphan object and a
// rerun re-Puts the same deterministic key before pointing again. Dry-run
// verifies and counts without writing anywhere. Candidate ids are collected
// up front so skipped rows never loop.
func (s *Store) MigrateBlobs(ctx context.Context, bs blobstore.Store, dryRun bool) (BlobMigrateResult, error) {
	var res BlobMigrateResult
	if bs == nil {
		return res, ErrBlobUnavailable
	}
	type inboundCandidate struct{ id, projectID string }
	var inboundCandidates []inboundCandidate
	rows, err := s.db.Query(ctx, `SELECT id, project_id FROM inbound_messages WHERE raw IS NOT NULL AND blob_key IS NULL ORDER BY id`)
	if err != nil {
		return res, fmt.Errorf("list inbound bodies to migrate: %w", err)
	}
	for rows.Next() {
		var c inboundCandidate
		if err := rows.Scan(&c.id, &c.projectID); err != nil {
			rows.Close()
			return res, fmt.Errorf("scan inbound candidate: %w", err)
		}
		inboundCandidates = append(inboundCandidates, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return res, err
	}
	rows.Close()

	for _, c := range inboundCandidates {
		var raw, sha []byte
		err := s.db.QueryRow(ctx, `SELECT raw, sha256 FROM inbound_messages WHERE id = $1 AND raw IS NOT NULL AND blob_key IS NULL`, c.id).Scan(&raw, &sha)
		if err != nil {
			if err == pgx.ErrNoRows {
				continue // migrated or nulled by a concurrent run
			}
			return res, fmt.Errorf("read inbound %s to migrate: %w", c.id, err)
		}
		sum := sha256.Sum256(raw)
		if !bytes.Equal(sum[:], sha) {
			res.Skipped++
			continue
		}
		res.Inbound++
		if dryRun {
			continue
		}
		key := inboundBlobKey(c.projectID, c.id)
		if err := bs.Put(ctx, key, raw); err != nil {
			return res, fmt.Errorf("migrate inbound %s: %w", c.id, err)
		}
		if _, err := s.db.Exec(ctx, `UPDATE inbound_messages SET blob_key = $2, raw = NULL WHERE id = $1 AND raw IS NOT NULL`, c.id, key); err != nil {
			return res, fmt.Errorf("point inbound %s at object: %w", c.id, err)
		}
	}

	type attachmentCandidate struct {
		emailID, projectID string
		position           int
	}
	var attachmentCandidates []attachmentCandidate
	rows, err = s.db.Query(ctx, `SELECT a.email_id, e.project_id, a.position FROM email_attachments a
		JOIN emails e ON e.id = a.email_id
		WHERE a.content IS NOT NULL AND a.content_key IS NULL ORDER BY a.email_id, a.position`)
	if err != nil {
		return res, fmt.Errorf("list attachment bodies to migrate: %w", err)
	}
	for rows.Next() {
		var c attachmentCandidate
		if err := rows.Scan(&c.emailID, &c.projectID, &c.position); err != nil {
			rows.Close()
			return res, fmt.Errorf("scan attachment candidate: %w", err)
		}
		attachmentCandidates = append(attachmentCandidates, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return res, err
	}
	rows.Close()

	for _, c := range attachmentCandidates {
		var content []byte
		var sizeBytes int64
		err := s.db.QueryRow(ctx, `SELECT content, size_bytes FROM email_attachments
			WHERE email_id = $1 AND position = $2 AND content IS NOT NULL AND content_key IS NULL`,
			c.emailID, c.position).Scan(&content, &sizeBytes)
		if err != nil {
			if err == pgx.ErrNoRows {
				continue
			}
			return res, fmt.Errorf("read attachment %s/%d to migrate: %w", c.emailID, c.position, err)
		}
		if int64(len(content)) != sizeBytes {
			res.Skipped++
			continue
		}
		res.Attachments++
		if dryRun {
			continue
		}
		key := attachmentBlobKey(c.projectID, c.emailID, c.position)
		if err := bs.Put(ctx, key, content); err != nil {
			return res, fmt.Errorf("migrate attachment %s/%d: %w", c.emailID, c.position, err)
		}
		if _, err := s.db.Exec(ctx, `UPDATE email_attachments SET content_key = $3, content = NULL WHERE email_id = $1 AND position = $2 AND content IS NOT NULL`, c.emailID, c.position, key); err != nil {
			return res, fmt.Errorf("point attachment %s/%d at object: %w", c.emailID, c.position, err)
		}
	}
	return res, nil
}

// RestoreBlobs is MigrateBlobs in reverse: every object-backed body in bs is
// fetched, verified (inbound against the row's sha256, attachments against
// size_bytes), written back to its bytea column, and its pointer nulled in
// one UPDATE; only then is the object deleted. A crash between the UPDATE
// and the Delete leaves an orphan object at a deterministic key, never a
// lost body, and a rerun is a no-op for restored rows. Dry-run verifies and
// counts without writing anywhere (and never deletes). Rows whose object is
// missing or fails verification are skipped and stay object-backed, so the
// object-storage migration's Down keeps refusing until they are dealt with.
// Once this reports zero object-backed rows remain, `herald migrate down`
// can roll the object-storage migration back.
func (s *Store) RestoreBlobs(ctx context.Context, bs blobstore.Store, dryRun bool) (BlobMigrateResult, error) {
	var res BlobMigrateResult
	if bs == nil {
		return res, ErrBlobUnavailable
	}
	type inboundCandidate struct{ id, key string }
	var inboundCandidates []inboundCandidate
	rows, err := s.db.Query(ctx, `SELECT id, blob_key FROM inbound_messages WHERE blob_key IS NOT NULL AND raw IS NULL ORDER BY id`)
	if err != nil {
		return res, fmt.Errorf("list inbound bodies to restore: %w", err)
	}
	for rows.Next() {
		var c inboundCandidate
		if err := rows.Scan(&c.id, &c.key); err != nil {
			rows.Close()
			return res, fmt.Errorf("scan inbound candidate: %w", err)
		}
		inboundCandidates = append(inboundCandidates, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return res, err
	}
	rows.Close()

	for _, c := range inboundCandidates {
		var sha []byte
		err := s.db.QueryRow(ctx, `SELECT sha256 FROM inbound_messages WHERE id = $1 AND blob_key = $2 AND raw IS NULL`, c.id, c.key).Scan(&sha)
		if err != nil {
			if err == pgx.ErrNoRows {
				continue // restored or nulled by a concurrent run
			}
			return res, fmt.Errorf("read inbound %s to restore: %w", c.id, err)
		}
		raw, err := bs.Get(ctx, c.key)
		if err != nil {
			if errors.Is(err, blobstore.ErrNotFound) {
				res.Skipped++
				continue
			}
			return res, fmt.Errorf("fetch inbound %s object: %w", c.id, err)
		}
		sum := sha256.Sum256(raw)
		if !bytes.Equal(sum[:], sha) {
			res.Skipped++
			continue
		}
		if dryRun {
			res.Inbound++
			continue
		}
		tag, err := s.db.Exec(ctx, `UPDATE inbound_messages SET raw = $3, blob_key = NULL WHERE id = $1 AND blob_key = $2 AND raw IS NULL`, c.id, c.key, raw)
		if err != nil {
			return res, fmt.Errorf("restore inbound %s to bytea: %w", c.id, err)
		}
		if tag.RowsAffected() == 0 {
			continue // restored by a concurrent run
		}
		res.Inbound++
		if err := bs.Delete(ctx, c.key); err != nil {
			return res, fmt.Errorf("restore inbound %s: row is back in bytea but object %s was not deleted (orphan left): %w", c.id, c.key, err)
		}
	}

	type attachmentCandidate struct {
		emailID  string
		position int
		key      string
	}
	var attachmentCandidates []attachmentCandidate
	rows, err = s.db.Query(ctx, `SELECT email_id, position, content_key FROM email_attachments
		WHERE content_key IS NOT NULL AND content IS NULL ORDER BY email_id, position`)
	if err != nil {
		return res, fmt.Errorf("list attachment bodies to restore: %w", err)
	}
	for rows.Next() {
		var c attachmentCandidate
		if err := rows.Scan(&c.emailID, &c.position, &c.key); err != nil {
			rows.Close()
			return res, fmt.Errorf("scan attachment candidate: %w", err)
		}
		attachmentCandidates = append(attachmentCandidates, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return res, err
	}
	rows.Close()

	for _, c := range attachmentCandidates {
		var sizeBytes int64
		err := s.db.QueryRow(ctx, `SELECT size_bytes FROM email_attachments
			WHERE email_id = $1 AND position = $2 AND content_key = $3 AND content IS NULL`,
			c.emailID, c.position, c.key).Scan(&sizeBytes)
		if err != nil {
			if err == pgx.ErrNoRows {
				continue
			}
			return res, fmt.Errorf("read attachment %s/%d to restore: %w", c.emailID, c.position, err)
		}
		content, err := bs.Get(ctx, c.key)
		if err != nil {
			if errors.Is(err, blobstore.ErrNotFound) {
				res.Skipped++
				continue
			}
			return res, fmt.Errorf("fetch attachment %s/%d object: %w", c.emailID, c.position, err)
		}
		if int64(len(content)) != sizeBytes {
			res.Skipped++
			continue
		}
		if dryRun {
			res.Attachments++
			continue
		}
		tag, err := s.db.Exec(ctx, `UPDATE email_attachments SET content = $4, content_key = NULL WHERE email_id = $1 AND position = $2 AND content_key = $3 AND content IS NULL`, c.emailID, c.position, c.key, content)
		if err != nil {
			return res, fmt.Errorf("restore attachment %s/%d to bytea: %w", c.emailID, c.position, err)
		}
		if tag.RowsAffected() == 0 {
			continue
		}
		res.Attachments++
		if err := bs.Delete(ctx, c.key); err != nil {
			return res, fmt.Errorf("restore attachment %s/%d: row is back in bytea but object %s was not deleted (orphan left): %w", c.emailID, c.position, c.key, err)
		}
	}
	return res, nil
}
