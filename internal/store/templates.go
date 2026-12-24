package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
	"github.com/Dvorinka/herald/internal/render"
)

// ErrInvalidTemplate means the merged template content has no subject or no
// body part. Handlers validate first; this guards concurrent updates.
var ErrInvalidTemplate = errors.New("invalid template")

type Template struct {
	ID        string
	ProjectID string
	Name      string
	Version   int
	Subject   string
	HTML      *string
	Text      *string
	// Blocks are the editor blocks the current version was authored from
	// (raw JSON array of {type, props}), or nil when it has none.
	Blocks json.RawMessage
	// Variables are the placeholder names the current version uses.
	Variables []string
	// Format is "html" (default) or "mjml" (HTML column holds MJML source).
	Format    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type TemplateVersion struct {
	TemplateID string
	Version    int
	Subject    string
	HTML       *string
	Text       *string
	Blocks     json.RawMessage
	Variables  []string
	Format     string
	CreatedAt  time.Time
}

// BlocksPatch is the tri-state for blocks on update: the zero value keeps the
// current version's blocks, Set with a nil Raw clears them (SQL NULL), and
// Set with a Raw array replaces them. The API layer validates and normalizes
// the raw JSON (null/[] become a nil Raw) before it reaches the store.
type BlocksPatch struct {
	Set bool
	Raw []byte
}

const templateColumns = `t.id, t.project_id, t.name, v.version, v.subject, v.html, v.text, v.blocks, v.variables, v.format, t.created_at, t.updated_at`
const templateFrom = `FROM templates t JOIN template_versions v ON v.template_id = t.id AND v.version = t.current_version`

func scanTemplate(row pgx.Row) (Template, error) {
	var t Template
	var blocks []byte
	if err := row.Scan(&t.ID, &t.ProjectID, &t.Name, &t.Version, &t.Subject, &t.HTML, &t.Text, &blocks, &t.Variables, &t.Format, &t.CreatedAt, &t.UpdatedAt); err != nil {
		return Template{}, err
	}
	t.Blocks = blocks
	if t.Variables == nil {
		t.Variables = []string{}
	}
	if t.Format == "" {
		t.Format = "html"
	}
	return t, nil
}

// CreateTemplate inserts a template and its version 1 in one transaction.
// Empty html/text parts are stored as NULL; a nil blocks stores no blocks.
func (s *Store) CreateTemplate(ctx context.Context, projectID, name, subject string, html, text *string, blocks []byte) (Template, error) {
	return s.CreateTemplateFormat(ctx, projectID, name, subject, html, text, blocks, "html")
}

// CreateTemplateFormat is CreateTemplate with an explicit template format
// ("html" default, or "mjml" whose HTML field holds MJML source).
func (s *Store) CreateTemplateFormat(ctx context.Context, projectID, name, subject string, html, text *string, blocks []byte, format string) (Template, error) {
	if format == "" {
		format = "html"
	}
	t := Template{ID: id.New("tp"), ProjectID: projectID, Name: name, Version: 1, Subject: subject, HTML: emptyToNil(html), Text: emptyToNil(text), Blocks: blocks, Format: format}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Template{}, err
	}
	defer tx.Rollback(ctx)
	if err := tx.QueryRow(ctx, `
		INSERT INTO templates (id, project_id, name) VALUES ($1, $2, $3)
		RETURNING created_at, updated_at`, t.ID, projectID, name).Scan(&t.CreatedAt, &t.UpdatedAt); err != nil {
		if isUniqueViolation(err) {
			return Template{}, ErrExists
		}
		return Template{}, fmt.Errorf("create template: %w", err)
	}
	t.Variables = render.Variables(&t.Subject, t.HTML, t.Text)
	var created time.Time
	if err := tx.QueryRow(ctx, `
		INSERT INTO template_versions (template_id, project_id, version, subject, html, text, blocks, variables, format)
		VALUES ($1, $2, 1, $3, $4, $5, $6, $7, $8) RETURNING created_at`,
		t.ID, projectID, subject, t.HTML, t.Text, t.Blocks, t.Variables, t.Format).Scan(&created); err != nil {
		return Template{}, fmt.Errorf("create template version: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Template{}, fmt.Errorf("commit template: %w", err)
	}
	return t, nil
}

func (s *Store) GetTemplate(ctx context.Context, projectID, templateID string) (Template, error) {
	t, err := scanTemplate(s.db.QueryRow(ctx, `SELECT `+templateColumns+` `+templateFrom+` WHERE t.project_id = $1 AND t.id = $2`, projectID, templateID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Template{}, ErrNotFound
	}
	if err != nil {
		return Template{}, fmt.Errorf("read template: %w", err)
	}
	return t, nil
}

// GetTemplateVersion returns one pinned version. An unknown template and an
// unknown version are both ErrNotFound; the API answers 404 for either.
func (s *Store) GetTemplateVersion(ctx context.Context, projectID, templateID string, version int) (TemplateVersion, error) {
	var v TemplateVersion
	var blocks []byte
	err := s.db.QueryRow(ctx, `
		SELECT template_id, version, subject, html, text, blocks, variables, format, created_at FROM template_versions
		WHERE project_id = $1 AND template_id = $2 AND version = $3`, projectID, templateID, version,
	).Scan(&v.TemplateID, &v.Version, &v.Subject, &v.HTML, &v.Text, &blocks, &v.Variables, &v.Format, &v.CreatedAt)
	if v.Format == "" {
		v.Format = "html"
	}
	v.Blocks = blocks
	if errors.Is(err, pgx.ErrNoRows) {
		return TemplateVersion{}, ErrNotFound
	}
	if err != nil {
		return TemplateVersion{}, fmt.Errorf("read template version: %w", err)
	}
	if v.Variables == nil {
		v.Variables = []string{}
	}
	return v, nil
}

// ListTemplates returns summaries newest first. Bodies are selected as NULL
// so a long list never ships every template's HTML; GetTemplate has them.
func (s *Store) ListTemplates(ctx context.Context, projectID string) ([]Template, error) {
	rows, err := s.db.Query(ctx, `
		SELECT t.id, t.project_id, t.name, v.version, v.subject, NULL::text, NULL::text, NULL::jsonb, v.variables, v.format, t.created_at, t.updated_at
		`+templateFrom+`
		WHERE t.project_id = $1 ORDER BY t.created_at DESC, t.id DESC`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list templates: %w", err)
	}
	defer rows.Close()
	var out []Template
	for rows.Next() {
		t, err := scanTemplate(rows)
		if err != nil {
			return nil, fmt.Errorf("scan template: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ListTemplateVersions returns versions newest first, with content,
// cursor-paginated by version number (the cursor is the last version seen).
// Versions grow without bound as a template is edited, so the read never
// returns them all at once.
func (s *Store) ListTemplateVersions(ctx context.Context, projectID, templateID, cursor string, limit int) ([]TemplateVersion, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var exists bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM templates WHERE project_id = $1 AND id = $2)`, projectID, templateID).Scan(&exists); err != nil {
		return nil, "", err
	}
	if !exists {
		return nil, "", ErrNotFound
	}
	args := []any{projectID, templateID}
	where := "project_id = $1 AND template_id = $2"
	if cursor != "" {
		from, err := strconv.Atoi(cursor)
		if err != nil || from < 1 {
			return nil, "", ErrInvalidCursor
		}
		var seen bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM template_versions WHERE project_id = $1 AND template_id = $2 AND version = $3)`, projectID, templateID, from).Scan(&seen); err != nil {
			return nil, "", err
		}
		if !seen {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, from)
		where += fmt.Sprintf(" AND version < $%d", len(args))
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(ctx, `
		SELECT template_id, version, subject, html, text, blocks, variables, format, created_at FROM template_versions
		WHERE `+where+` ORDER BY version DESC LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, "", fmt.Errorf("list template versions: %w", err)
	}
	defer rows.Close()
	var out []TemplateVersion
	for rows.Next() {
		var v TemplateVersion
		var blocks []byte
		if err := rows.Scan(&v.TemplateID, &v.Version, &v.Subject, &v.HTML, &v.Text, &blocks, &v.Variables, &v.Format, &v.CreatedAt); err != nil {
			return nil, "", fmt.Errorf("scan template version: %w", err)
		}
		v.Blocks = blocks
		if v.Variables == nil {
			v.Variables = []string{}
		}
		if v.Format == "" {
			v.Format = "html"
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		next = strconv.Itoa(out[limit-1].Version)
		out = out[:limit]
	}
	return out, next, nil
}

// UpdateTemplate appends a new version. A nil field keeps the current
// version's value; a non-nil empty html/text clears that part. Blocks follow
// the BlocksPatch tri-state (keep / clear / replace). The templates row lock
// serializes concurrent updates so version numbers never collide.
func (s *Store) UpdateTemplate(ctx context.Context, projectID, templateID string, subject, html, text *string, blocks BlocksPatch) (Template, error) {
	return s.UpdateTemplateNamed(ctx, projectID, templateID, nil, subject, html, text, blocks)
}

// UpdateTemplateNamed is UpdateTemplate with an optional rename applied in
// the same transaction. A name already used in the project returns ErrExists.
func (s *Store) UpdateTemplateNamed(ctx context.Context, projectID, templateID string, name, subject, html, text *string, blocks BlocksPatch) (Template, error) {
	return s.UpdateTemplateNamedFormat(ctx, projectID, templateID, name, subject, html, text, blocks, nil)
}

// UpdateTemplateNamedFormat is UpdateTemplateNamed with an optional format
// change ("html" or "mjml"), applied to the new version.
func (s *Store) UpdateTemplateNamedFormat(ctx context.Context, projectID, templateID string, name, subject, html, text *string, blocks BlocksPatch, format *string) (Template, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Template{}, err
	}
	defer tx.Rollback(ctx)
	var t Template
	var curBlocks []byte
	if err := tx.QueryRow(ctx, `SELECT `+templateColumns+` `+templateFrom+` WHERE t.project_id = $1 AND t.id = $2 FOR UPDATE OF t`, projectID, templateID).Scan(
		&t.ID, &t.ProjectID, &t.Name, &t.Version, &t.Subject, &t.HTML, &t.Text, &curBlocks, &t.Variables, &t.Format, &t.CreatedAt, &t.UpdatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Template{}, ErrNotFound
		}
		return Template{}, fmt.Errorf("read template: %w", err)
	}
	if t.Format == "" {
		t.Format = "html"
	}
	t.Blocks = curBlocks
	if name != nil {
		t.Name = *name
	}
	if format != nil {
		t.Format = *format
	}
	if subject != nil {
		t.Subject = *subject
	}
	if html != nil {
		t.HTML = emptyToNil(html)
	}
	if text != nil {
		t.Text = emptyToNil(text)
	}
	if blocks.Set {
		t.Blocks = blocks.Raw
	}
	if (t.HTML == nil || *t.HTML == "") && (t.Text == nil || *t.Text == "") {
		return Template{}, ErrInvalidTemplate
	}
	if name != nil {
		if _, err := tx.Exec(ctx, `UPDATE templates SET name = $2 WHERE id = $1`, t.ID, t.Name); err != nil {
			if isUniqueViolation(err) {
				return Template{}, ErrExists
			}
			return Template{}, fmt.Errorf("rename template: %w", err)
		}
	}
	next := t.Version + 1
	t.Variables = render.Variables(&t.Subject, t.HTML, t.Text)
	if _, err := tx.Exec(ctx, `
		INSERT INTO template_versions (template_id, project_id, version, subject, html, text, blocks, variables, format)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, t.ID, projectID, next, t.Subject, t.HTML, t.Text, t.Blocks, t.Variables, t.Format); err != nil {
		return Template{}, fmt.Errorf("create template version: %w", err)
	}
	if err := tx.QueryRow(ctx, `UPDATE templates SET current_version = $2, updated_at = now() WHERE id = $1 RETURNING updated_at`, t.ID, next).Scan(&t.UpdatedAt); err != nil {
		return Template{}, fmt.Errorf("advance template version: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Template{}, fmt.Errorf("commit template update: %w", err)
	}
	t.Version = next
	return t, nil
}

// RenameTemplate updates only the template name without appending a version.
// A name already used in the project returns ErrExists.
func (s *Store) RenameTemplate(ctx context.Context, projectID, templateID, name string) (Template, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Template{}, err
	}
	defer tx.Rollback(ctx)
	var t Template
	var blocks []byte
	if err := tx.QueryRow(ctx, `SELECT `+templateColumns+` `+templateFrom+` WHERE t.project_id = $1 AND t.id = $2 FOR UPDATE OF t`, projectID, templateID).Scan(
		&t.ID, &t.ProjectID, &t.Name, &t.Version, &t.Subject, &t.HTML, &t.Text, &blocks, &t.Variables, &t.Format, &t.CreatedAt, &t.UpdatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Template{}, ErrNotFound
		}
		return Template{}, fmt.Errorf("read template: %w", err)
	}
	t.Blocks = blocks
	if err := tx.QueryRow(ctx, `UPDATE templates SET name = $2, updated_at = now() WHERE id = $1 RETURNING updated_at`, t.ID, name).Scan(&t.UpdatedAt); err != nil {
		if isUniqueViolation(err) {
			return Template{}, ErrExists
		}
		return Template{}, fmt.Errorf("rename template: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Template{}, fmt.Errorf("commit template rename: %w", err)
	}
	t.Name = name
	return t, nil
}

func (s *Store) DeleteTemplate(ctx context.Context, projectID, templateID string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM templates WHERE project_id = $1 AND id = $2`, projectID, templateID)
	if err != nil {
		return fmt.Errorf("delete template: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func emptyToNil(s *string) *string {
	if s == nil || *s == "" {
		return nil
	}
	return s
}
