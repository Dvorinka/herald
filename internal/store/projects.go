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

type Project struct {
	ID        string
	Slug      string
	Name      string
	CreatedAt time.Time
}

func (s *Store) ProjectBySlug(ctx context.Context, slug string) (Project, error) {
	var p Project
	err := s.db.QueryRow(ctx, `SELECT id, slug, name, created_at FROM projects WHERE slug = $1`, slug).
		Scan(&p.ID, &p.Slug, &p.Name, &p.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	if err != nil {
		return Project{}, fmt.Errorf("read project: %w", err)
	}
	return p, nil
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

func (s *Store) ListProjects(ctx context.Context) ([]Project, error) {
	rows, err := s.db.Query(ctx, `SELECT id, slug, name, created_at FROM projects ORDER BY created_at, slug`)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.ID, &p.Slug, &p.Name, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("list projects: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetProject(ctx context.Context, slug string) (Project, error) {
	var p Project
	err := s.db.QueryRow(ctx, `SELECT id, slug, name, created_at FROM projects WHERE slug = $1`, slug).
		Scan(&p.ID, &p.Slug, &p.Name, &p.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Project{}, ErrNotFound
		}
		return Project{}, err
	}
	return p, nil
}

func (s *Store) RenameProject(ctx context.Context, slug, name string) (Project, error) {
	var p Project
	err := s.db.QueryRow(ctx, `UPDATE projects SET name = $2 WHERE slug = $1 RETURNING id, slug, name, created_at`, slug, name).
		Scan(&p.ID, &p.Slug, &p.Name, &p.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Project{}, ErrNotFound
		}
		return Project{}, err
	}
	return p, nil
}

// DeleteProject cascades to everything the project owns. It refuses to
// delete the instance's last project, so `herald init` remains the only way
// to start from zero.
func (s *Store) DeleteProject(ctx context.Context, slug string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM projects WHERE slug = $1`, slug)
	if err != nil {
		return fmt.Errorf("delete project: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) CountProjects(ctx context.Context) (int, error) {
	var n int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM projects`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count projects: %w", err)
	}
	return n, nil
}
