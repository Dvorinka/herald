package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/id"
)

type APIKey struct {
	ID          string
	ProjectID   string
	ProjectSlug string
	Name        string
	Prefix      string
	Scopes      []string
	CreatedAt   time.Time
	LastUsedAt  *time.Time
	RevokedAt   *time.Time
	// Test marks a test-mode key (hk_test_… prefix): sends are accepted and
	// evented but never handed to a provider.
	Test bool
}

func (k *APIKey) finish() { k.Test = apikey.IsTestPrefix(k.Prefix) }

// Authenticate finds the live key with this hash and notes that it was used.
// Revoked and unknown keys are both ErrNotFound.
func (s *Store) Authenticate(ctx context.Context, hash []byte) (APIKey, error) {
	var k APIKey
	err := s.db.QueryRow(ctx, `
		SELECT k.id, k.project_id, p.slug, k.name, k.prefix, k.scopes, k.created_at, k.last_used_at, k.revoked_at
		FROM api_keys k JOIN projects p ON p.id = k.project_id
		WHERE k.hash = $1 AND k.revoked_at IS NULL`, hash,
	).Scan(&k.ID, &k.ProjectID, &k.ProjectSlug, &k.Name, &k.Prefix, &k.Scopes, &k.CreatedAt, &k.LastUsedAt, &k.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return APIKey{}, ErrNotFound
	}
	if err != nil {
		return APIKey{}, fmt.Errorf("authenticate: %w", err)
	}
	// A write per request is wasted work; minute precision is plenty.
	if k.LastUsedAt == nil || time.Since(*k.LastUsedAt) > time.Minute {
		if _, err := s.db.Exec(ctx, `UPDATE api_keys SET last_used_at = now() WHERE id = $1`, k.ID); err != nil {
			return APIKey{}, fmt.Errorf("mark key used: %w", err)
		}
	}
	k.finish()
	return k, nil
}

// CreateAPIKey stores only the hash and returns the plaintext key once.
func (s *Store) CreateAPIKey(ctx context.Context, projectID, name string, scopes []apikey.Scope) (APIKey, string, error) {
	return s.createAPIKey(ctx, projectID, name, scopes, false)
}

// CreateTestAPIKey is CreateAPIKey for a test-mode key (hk_test_…).
func (s *Store) CreateTestAPIKey(ctx context.Context, projectID, name string, scopes []apikey.Scope) (APIKey, string, error) {
	return s.createAPIKey(ctx, projectID, name, scopes, true)
}

func (s *Store) createAPIKey(ctx context.Context, projectID, name string, scopes []apikey.Scope, test bool) (APIKey, string, error) {
	plain, prefix, hash := apikey.New()
	if test {
		plain, prefix, hash = apikey.NewTest()
	}
	k := APIKey{ID: id.New("key"), ProjectID: projectID, Name: name, Prefix: prefix}
	for _, sc := range scopes {
		k.Scopes = append(k.Scopes, string(sc))
	}
	err := s.db.QueryRow(ctx, `
		INSERT INTO api_keys (id, project_id, name, prefix, hash, scopes)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING created_at`, k.ID, projectID, name, prefix, hash, k.Scopes,
	).Scan(&k.CreatedAt)
	if err != nil {
		return APIKey{}, "", fmt.Errorf("create api key: %w", err)
	}
	k.finish()
	return k, plain, nil
}

func (s *Store) ListAPIKeys(ctx context.Context, projectID string) ([]APIKey, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id, project_id, name, prefix, scopes, created_at, last_used_at, revoked_at
		FROM api_keys WHERE project_id = $1 ORDER BY created_at DESC, id DESC`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list api keys: %w", err)
	}
	defer rows.Close()
	var out []APIKey
	for rows.Next() {
		var k APIKey
		if err := rows.Scan(&k.ID, &k.ProjectID, &k.Name, &k.Prefix, &k.Scopes, &k.CreatedAt, &k.LastUsedAt, &k.RevokedAt); err != nil {
			return nil, fmt.Errorf("scan api key: %w", err)
		}
		k.finish()
		out = append(out, k)
	}
	return out, rows.Err()
}

// RevokeAPIKey disables a key. It never deletes the audit row.
func (s *Store) RevokeAPIKey(ctx context.Context, projectID, keyID string) error {
	tag, err := s.db.Exec(ctx, `
		UPDATE api_keys SET revoked_at = now()
		WHERE project_id = $1 AND id = $2 AND revoked_at IS NULL`, projectID, keyID)
	if err != nil {
		return fmt.Errorf("revoke api key: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
