package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/blobstore"
)

// BlobMigrateResult counts bodies moved (or, in dry-run, movable) to object
// storage. Skipped counts rows left in bytea because their bytes failed
// verification; they stay readable and can be re-run after inspection.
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
