package store

import (
	"context"
	"fmt"
	"time"
)

// OrphanSweepResult counts one SweepOrphanObjects run. Candidates are
// unreferenced objects old enough to delete; Deleted stays 0 on a dry run.
type OrphanSweepResult struct {
	Listed     int
	Candidates int
	Deleted    int
	Failed     int
}

// SweepOrphanObjects deletes stored objects no row references any more.
// Best-effort deletes in the create, sandbox-clear and retention paths can
// leave unreachable objects behind; this sweep is the backstop.
//
// Safety: objects are listed first, then the referenced-key set is read, so
// a body written after the listing has a LastModified after the snapshot
// and cannot be a candidate. Only objects last modified before
// now-grace are candidates: the grace window covers a create that Put its
// object before committing its row, which a listing taken mid-create would
// otherwise see as unreferenced. grace 0 removes that protection and is an
// explicit operator choice.
func (s *Store) SweepOrphanObjects(ctx context.Context, grace time.Duration, dryRun bool) (OrphanSweepResult, error) {
	var res OrphanSweepResult
	if s.blobs == nil {
		return res, ErrBlobUnavailable
	}
	if grace < 0 {
		return res, fmt.Errorf("sweep orphan objects: grace must not be negative")
	}
	listed, err := s.blobs.List(ctx, "")
	if err != nil {
		return res, fmt.Errorf("sweep orphan objects: list: %w", err)
	}
	res.Listed = len(listed)
	referenced := make(map[string]bool)
	for _, query := range []string{
		`SELECT blob_key FROM inbound_messages WHERE blob_key IS NOT NULL`,
		`SELECT content_key FROM email_attachments WHERE content_key IS NOT NULL`,
	} {
		rows, err := s.db.Query(ctx, query)
		if err != nil {
			return res, fmt.Errorf("sweep orphan objects: read referenced keys: %w", err)
		}
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err != nil {
				rows.Close()
				return res, fmt.Errorf("sweep orphan objects: read referenced keys: %w", err)
			}
			referenced[key] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return res, fmt.Errorf("sweep orphan objects: read referenced keys: %w", err)
		}
		rows.Close()
	}
	cutoff := time.Now().UTC().Add(-grace)
	for _, obj := range listed {
		if referenced[obj.Key] || !obj.LastModified.Before(cutoff) {
			continue
		}
		res.Candidates++
		if dryRun {
			continue
		}
		if err := s.blobs.Delete(ctx, obj.Key); err != nil {
			res.Failed++
			continue
		}
		res.Deleted++
	}
	return res, nil
}
