package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/id"
)

type Project struct {
	ID        string
	Slug      string
	Name      string
	CreatedAt time.Time
}

// CreateProject makes a project and its first API key in one statement, so
// a project never exists without a way in. It returns the key once; only
// its hash is stored.
func (s *Store) CreateProject(ctx context.Context, slug, name string, scopes []apikey.Scope) (Project, APIKey, string, error) {
	key, prefix, hash := apikey.New()
	p := Project{ID: id.New("prj"), Slug: slug, Name: name}
	k := APIKey{ID: id.New("key"), ProjectID: p.ID, ProjectSlug: slug, Name: "First key", Prefix: prefix}
	for _, sc := range scopes {
		k.Scopes = append(k.Scopes, string(sc))
	}
	err := s.db.QueryRow(ctx, `
		WITH p AS (
			INSERT INTO projects (id, slug, name) VALUES ($1, $2, $3)
			RETURNING id, created_at
		)
		INSERT INTO api_keys (id, project_id, name, prefix, hash, scopes)
		SELECT $4, p.id, $5, $6, $7, $8 FROM p
		RETURNING (SELECT created_at FROM p)`,
		p.ID, p.Slug, p.Name, k.ID, k.Name, k.Prefix, hash, k.Scopes,
	).Scan(&p.CreatedAt)
	if isUniqueViolation(err) {
		return Project{}, APIKey{}, "", fmt.Errorf("project %s: %w", slug, ErrExists)
	}
	if err != nil {
		return Project{}, APIKey{}, "", fmt.Errorf("create project: %w", err)
	}
	return p, k, key, nil
}

// TrackingEnabled reports the project's open/click tracking opt-in. It
// defaults to false (privacy by default) until an operator enables it.
func (s *Store) TrackingEnabled(ctx context.Context, projectID string) (bool, error) {
	var enabled bool
	err := s.db.QueryRow(ctx, `SELECT tracking_enabled FROM projects WHERE id = $1`, projectID).Scan(&enabled)
	if err == pgx.ErrNoRows {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("read tracking setting: %w", err)
	}
	return enabled, nil
}

func (s *Store) SetTrackingEnabled(ctx context.Context, projectID string, enabled bool) error {
	tag, err := s.db.Exec(ctx, `UPDATE projects SET tracking_enabled = $2 WHERE id = $1`, projectID, enabled)
	if err != nil {
		return fmt.Errorf("set tracking setting: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
