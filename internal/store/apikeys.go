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
	Mode        string
	Scopes      []string
	CreatedAt   time.Time
	LastUsedAt  *time.Time
	RevokedAt   *time.Time
	// RateLimitKeyPerMinute / RateLimitProjectPerMinute are the project's
	// stored bucket overrides (nil = no override, the instance default
	// applies). Authenticate fills them from the projects row it already
	// joins, so the auth middleware resolves the effective limit with no
	// second query per request.
	RateLimitKeyPerMinute     *int
	RateLimitProjectPerMinute *int
}

// Authenticate finds the live key with this hash and notes that it was used.
// Revoked and unknown keys are both ErrNotFound.
func (s *Store) Authenticate(ctx context.Context, hash []byte) (APIKey, error) {
	var k APIKey
	var dbNow time.Time
	err := s.db.QueryRow(ctx, `
		SELECT k.id, k.project_id, p.slug, k.name, k.prefix, k.mode, k.scopes, k.created_at, k.last_used_at, k.revoked_at,
			p.rate_limit_key_per_minute, p.rate_limit_project_per_minute, now()
		FROM api_keys k JOIN projects p ON p.id = k.project_id
		WHERE k.hash = $1 AND k.revoked_at IS NULL`, hash,
	).Scan(&k.ID, &k.ProjectID, &k.ProjectSlug, &k.Name, &k.Prefix, &k.Mode, &k.Scopes, &k.CreatedAt, &k.LastUsedAt, &k.RevokedAt,
		&k.RateLimitKeyPerMinute, &k.RateLimitProjectPerMinute, &dbNow)
	if errors.Is(err, pgx.ErrNoRows) {
		return APIKey{}, ErrNotFound
	}
	if err != nil {
		return APIKey{}, fmt.Errorf("authenticate: %w", err)
	}
	// Minute precision is plenty. Judge staleness against Postgres time
	// (dbNow rode along on the SELECT above, so host clock skew cannot
	// widen or narrow the window) and skip the UPDATE entirely on the
	// common fresh path — it was a write round trip on every request.
	// The UPDATE keeps its own staleness predicate, so a key that goes
	// stale between the SELECT and the UPDATE is still only stamped
	// once. Marking is best-effort — a failed write must not 503 an
	// otherwise-valid key.
	if k.LastUsedAt == nil || dbNow.Sub(*k.LastUsedAt) >= time.Minute {
		tag, err := s.db.Exec(ctx, `
			UPDATE api_keys SET last_used_at = now()
			WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute')`, k.ID)
		if err == nil && tag.RowsAffected() == 1 {
			k.LastUsedAt = &dbNow
		}
	}
	return k, nil
}

// CreateAPIKey stores only the hash and returns the plaintext key once.
// A mode other than Test mints a live key. The optional actor records
// apikey.created in the same transaction; handlers pass actorOf(c).
func (s *Store) CreateAPIKey(ctx context.Context, projectID, name string, scopes []apikey.Scope, mode apikey.Mode, actors ...EventActor) (APIKey, string, error) {
	plain, prefix, hash := apikey.New(mode)
	if mode != apikey.Test {
		mode = apikey.Live
	}
	k := APIKey{ID: id.New("key"), ProjectID: projectID, Name: name, Prefix: prefix, Mode: string(mode)}
	for _, sc := range scopes {
		k.Scopes = append(k.Scopes, string(sc))
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return APIKey{}, "", fmt.Errorf("begin create api key: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	err = tx.QueryRow(ctx, `
		INSERT INTO api_keys (id, project_id, name, prefix, hash, scopes, mode)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING created_at`, k.ID, projectID, name, prefix, hash, k.Scopes, k.Mode,
	).Scan(&k.CreatedAt)
	if err != nil {
		return APIKey{}, "", fmt.Errorf("create api key: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "apikey.created", "api_key", k.ID, map[string]any{
		"name": k.Name, "mode": k.Mode, "scopes": k.Scopes,
	}, firstActor(actors)); err != nil {
		return APIKey{}, "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return APIKey{}, "", fmt.Errorf("commit create api key: %w", err)
	}
	return k, plain, nil
}

func (s *Store) ListAPIKeys(ctx context.Context, projectID string) ([]APIKey, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id, project_id, name, prefix, mode, scopes, created_at, last_used_at, revoked_at
		FROM api_keys WHERE project_id = $1 ORDER BY created_at DESC, id DESC`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list api keys: %w", err)
	}
	defer rows.Close()
	var out []APIKey
	for rows.Next() {
		var k APIKey
		if err := rows.Scan(&k.ID, &k.ProjectID, &k.Name, &k.Prefix, &k.Mode, &k.Scopes, &k.CreatedAt, &k.LastUsedAt, &k.RevokedAt); err != nil {
			return nil, fmt.Errorf("scan api key: %w", err)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// RevokeAPIKey disables a key and records apikey.revoked in the same
// transaction. It never deletes the audit row.
func (s *Store) RevokeAPIKey(ctx context.Context, projectID, keyID string, actor EventActor) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin revoke api key: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var name string
	err = tx.QueryRow(ctx, `
		UPDATE api_keys SET revoked_at = now()
		WHERE project_id = $1 AND id = $2 AND revoked_at IS NULL
		RETURNING name`, projectID, keyID).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("revoke api key: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "apikey.revoked", "api_key", keyID, map[string]any{
		"name": name,
	}, actor); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit revoke api key: %w", err)
	}
	return nil
}
