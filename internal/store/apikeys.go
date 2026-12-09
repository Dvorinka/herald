package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

type APIKey struct {
	ID          string
	ProjectID   string
	ProjectSlug string
	Name        string
	Prefix      string
	Scopes      []string
}

// Authenticate finds the live key with this hash and notes that it was used.
// Revoked and unknown keys are both ErrNotFound.
func (s *Store) Authenticate(ctx context.Context, hash []byte) (APIKey, error) {
	var k APIKey
	var lastUsed *time.Time
	err := s.db.QueryRow(ctx, `
		SELECT k.id, k.project_id, p.slug, k.name, k.prefix, k.scopes, k.last_used_at
		FROM api_keys k JOIN projects p ON p.id = k.project_id
		WHERE k.hash = $1 AND k.revoked_at IS NULL`, hash,
	).Scan(&k.ID, &k.ProjectID, &k.ProjectSlug, &k.Name, &k.Prefix, &k.Scopes, &lastUsed)
	if errors.Is(err, pgx.ErrNoRows) {
		return APIKey{}, ErrNotFound
	}
	if err != nil {
		return APIKey{}, fmt.Errorf("authenticate: %w", err)
	}
	// A write per request is wasted work; minute precision is plenty.
	if lastUsed == nil || time.Since(*lastUsed) > time.Minute {
		if _, err := s.db.Exec(ctx, `UPDATE api_keys SET last_used_at = now() WHERE id = $1`, k.ID); err != nil {
			return APIKey{}, fmt.Errorf("mark key used: %w", err)
		}
	}
	return k, nil
}
