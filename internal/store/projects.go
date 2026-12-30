package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"golang.org/x/text/unicode/norm"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/id"
)

type Project struct {
	ID                string
	Slug              string
	Name              string
	DefaultProviderID *string
	BrandColor        *string
	BrandName         *string
	CreatedAt         time.Time
}

const projectColumns = `id, slug, name, default_provider_id, brand_color, brand_name, created_at`

func scanProject(row pgx.Row) (Project, error) {
	var p Project
	err := row.Scan(&p.ID, &p.Slug, &p.Name, &p.DefaultProviderID, &p.BrandColor, &p.BrandName, &p.CreatedAt)
	return p, err
}

func (s *Store) ProjectBySlug(ctx context.Context, slug string) (Project, error) {
	p, err := scanProject(s.db.QueryRow(ctx, `SELECT `+projectColumns+` FROM projects WHERE slug = $1`, slug))
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	if err != nil {
		return Project{}, fmt.Errorf("read project: %w", err)
	}
	return p, nil
}

// ProjectByID loads one project by its row id. The hosted preference pages
// resolve branding through it: their signed tokens carry the project id.
func (s *Store) ProjectByID(ctx context.Context, projectID string) (Project, error) {
	p, err := scanProject(s.db.QueryRow(ctx, `SELECT `+projectColumns+` FROM projects WHERE id = $1`, projectID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	if err != nil {
		return Project{}, fmt.Errorf("read project: %w", err)
	}
	return p, nil
}

// CreateProject makes a project and its first API key in one transaction,
// so a project never exists without a way in. It returns the key once;
// only its hash is stored. The optional actor records project.created in
// the same transaction.
func (s *Store) CreateProject(ctx context.Context, slug, name string, scopes []apikey.Scope, actors ...EventActor) (Project, APIKey, string, error) {
	return s.createProject(ctx, slug, name, scopes, "", actors...)
}

// CreateProjectWithOwner is CreateProject plus an owner membership for the
// dashboard user who created it, in the same transaction. Without it a
// session-created project is unreachable in the dashboard: the creator is
// not a member, so session auth resolves no project for it.
func (s *Store) CreateProjectWithOwner(ctx context.Context, slug, name string, scopes []apikey.Scope, ownerUserID string, actors ...EventActor) (Project, APIKey, string, error) {
	return s.createProject(ctx, slug, name, scopes, ownerUserID, actors...)
}

func (s *Store) createProject(ctx context.Context, slug, name string, scopes []apikey.Scope, ownerUserID string, actors ...EventActor) (Project, APIKey, string, error) {
	key, prefix, hash := apikey.New(apikey.Live)
	p := Project{ID: id.New("prj"), Slug: slug, Name: name}
	k := APIKey{ID: id.New("key"), ProjectID: p.ID, ProjectSlug: slug, Name: "First key", Prefix: prefix, Mode: string(apikey.Live)}
	for _, sc := range scopes {
		k.Scopes = append(k.Scopes, string(sc))
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Project{}, APIKey{}, "", fmt.Errorf("begin create project: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	err = tx.QueryRow(ctx, `
		INSERT INTO projects (id, slug, name) VALUES ($1, $2, $3)
		RETURNING created_at`, p.ID, p.Slug, p.Name,
	).Scan(&p.CreatedAt)
	if isUniqueViolation(err) {
		return Project{}, APIKey{}, "", fmt.Errorf("project %s: %w", slug, ErrExists)
	}
	if err != nil {
		return Project{}, APIKey{}, "", fmt.Errorf("create project: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO api_keys (id, project_id, name, prefix, hash, scopes, mode)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		k.ID, p.ID, k.Name, k.Prefix, hash, k.Scopes, k.Mode); err != nil {
		return Project{}, APIKey{}, "", fmt.Errorf("create first api key: %w", err)
	}
	if ownerUserID != "" {
		if _, err := tx.Exec(ctx, `
			INSERT INTO project_memberships (project_id, user_id, role)
			VALUES ($1, $2, 'owner')`, p.ID, ownerUserID); err != nil {
			return Project{}, APIKey{}, "", fmt.Errorf("grant creator owner membership: %w", err)
		}
	}
	if _, err := insertEventActorTx(ctx, tx, p.ID, "project.created", "project", p.ID, map[string]any{
		"slug": p.Slug, "name": p.Name,
	}, firstActor(actors)); err != nil {
		return Project{}, APIKey{}, "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return Project{}, APIKey{}, "", fmt.Errorf("commit create project: %w", err)
	}
	return p, k, key, nil
}

// personalProjectName names the workspace herald provisions implicitly. It
// stays within the API's 120-rune project-name limit even for the longest
// allowed user name.
func personalProjectName(userName string) string {
	const suffix = "'s project"
	name := strings.TrimSpace(userName)
	if name == "" {
		return "Personal project"
	}
	if utf8.RuneCountInString(name)+utf8.RuneCountInString(suffix) <= 120 {
		return name + suffix
	}
	keep := 120 - utf8.RuneCountInString(suffix)
	runes := []rune(name)
	return strings.TrimSpace(string(runes[:keep])) + suffix
}

// personalSlugBase mirrors the dashboard's slug derivation closely enough
// for the implicit workspace: lowercase ASCII letters and digits, accents
// decomposed away, everything else collapsed to single hyphens. The base is
// capped so numeric or random uniqueness suffixes stay inside the API's
// 63-character slug rule.
func personalSlugBase(name string) string {
	var b strings.Builder
	dashed := false
	for _, r := range norm.NFD.String(strings.ToLower(name)) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		ascii := r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
		if ascii {
			b.WriteRune(r)
			dashed = false
		} else if b.Len() > 0 && !dashed {
			b.WriteByte('-')
			dashed = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 48 {
		out = strings.Trim(out[:48], "-")
	}
	if out == "" {
		return "personal"
	}
	return out
}

func personalSlugCandidates(userName, projectID string) []string {
	base := personalSlugBase(userName)
	out := make([]string, 0, 21)
	out = append(out, base)
	for i := 2; i <= 20; i++ {
		out = append(out, fmt.Sprintf("%s-%d", base, i))
	}
	suffix := strings.ToLower(strings.TrimPrefix(projectID, "prj_"))
	if len(suffix) > 8 {
		suffix = suffix[len(suffix)-8:]
	}
	return append(out, base+"-"+suffix)
}

// EnsurePersonalProject returns the user's memberships, provisioning a
// personal project first when the account has none. Dashboard users are never
// tenantless: without this, removal from a project (or a first-run bootstrap
// on an empty instance) leaves an otherwise valid account unable to open any
// project screen. The implicit project deliberately gets no API key; creating
// one remains an explicit, copy-once action. The per-user advisory lock makes
// concurrent session reads idempotent.
func (s *Store) EnsurePersonalProject(ctx context.Context, u User, actor EventActor) ([]Membership, error) {
	memberships, err := s.ProjectsForUser(ctx, u.ID)
	if err != nil || len(memberships) > 0 {
		return memberships, err
	}
	for attempt := 0; attempt < 3; attempt++ {
		var memberships []Membership
		memberships, err = s.ensurePersonalProjectOnce(ctx, u, actor)
		if !errors.Is(err, ErrExists) {
			return memberships, err
		}
	}
	return nil, fmt.Errorf("ensure personal project: %w", err)
}

func (s *Store) ensurePersonalProjectOnce(ctx context.Context, u User, actor EventActor) ([]Membership, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin personal project: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('herald.personal-project:' || $1, 0))`, u.ID); err != nil {
		return nil, fmt.Errorf("lock personal project: %w", err)
	}
	memberships, err := projectsForUser(ctx, tx, u.ID)
	if err != nil {
		return nil, err
	}
	if len(memberships) > 0 {
		return memberships, nil
	}

	p := Project{ID: id.New("prj"), Name: personalProjectName(u.Name)}
	candidates := personalSlugCandidates(u.Name, p.ID)
	rows, err := tx.Query(ctx, `SELECT slug FROM projects WHERE slug = ANY($1)`, candidates)
	if err != nil {
		return nil, fmt.Errorf("check personal project slugs: %w", err)
	}
	taken := map[string]bool{}
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan personal project slug: %w", err)
		}
		taken[slug] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("check personal project slugs: %w", err)
	}
	for _, candidate := range candidates {
		if !taken[candidate] {
			p.Slug = candidate
			break
		}
	}
	if p.Slug == "" {
		return nil, fmt.Errorf("ensure personal project: no available slug")
	}

	if _, err := tx.Exec(ctx, `INSERT INTO projects (id, slug, name) VALUES ($1, $2, $3)`, p.ID, p.Slug, p.Name); err != nil {
		if isUniqueViolation(err) {
			return nil, fmt.Errorf("project %s: %w", p.Slug, ErrExists)
		}
		return nil, fmt.Errorf("create personal project: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO project_memberships (project_id, user_id, role) VALUES ($1, $2, 'owner')`, p.ID, u.ID); err != nil {
		if isUniqueViolation(err) {
			return nil, fmt.Errorf("personal project membership: %w", ErrExists)
		}
		return nil, fmt.Errorf("grant personal project ownership: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, p.ID, "project.created", "project", p.ID, map[string]any{
		"slug": p.Slug, "name": p.Name,
	}, actor); err != nil {
		return nil, err
	}
	memberships, err = projectsForUser(ctx, tx, u.ID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit personal project: %w", err)
	}
	return memberships, nil
}

func (s *Store) ListProjects(ctx context.Context) ([]Project, error) {
	rows, err := s.db.Query(ctx, `SELECT `+projectColumns+` FROM projects ORDER BY created_at, slug`)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, fmt.Errorf("list projects: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetProject(ctx context.Context, slug string) (Project, error) {
	p, err := scanProject(s.db.QueryRow(ctx, `SELECT `+projectColumns+` FROM projects WHERE slug = $1`, slug))
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	return p, err
}

// UpdateProject writes the merged row and records project.updated in the
// same transaction; the handler merges partial input onto the current
// project first, so omitted fields keep their values and a nil
// defaultProviderID clears the project default.
func (s *Store) UpdateProject(ctx context.Context, slug, name string, defaultProviderID, brandColor, brandName *string, actor EventActor) (Project, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Project{}, fmt.Errorf("begin update project: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	p, err := scanProject(tx.QueryRow(ctx, `
		UPDATE projects SET name = $2, default_provider_id = $3, brand_color = $4, brand_name = $5 WHERE slug = $1
		RETURNING `+projectColumns, slug, name, defaultProviderID, brandColor, brandName))
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	if err != nil {
		return Project{}, err
	}
	if _, err := insertEventActorTx(ctx, tx, p.ID, "project.updated", "project", p.ID, map[string]any{
		"slug": p.Slug, "name": p.Name, "default_provider_id": defaultProviderID,
		"brand_color": brandColor, "brand_name": brandName,
	}, actor); err != nil {
		return Project{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Project{}, fmt.Errorf("commit update project: %w", err)
	}
	return p, nil
}

// ProjectDefaultProviderID returns the project's default provider row id,
// or nil when the project has none (sends then use the instance provider).
func (s *Store) ProjectDefaultProviderID(ctx context.Context, projectID string) (*string, error) {
	var id *string
	err := s.db.QueryRow(ctx, `SELECT default_provider_id FROM projects WHERE id = $1`, projectID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read project default provider: %w", err)
	}
	return id, nil
}

// DeleteProject cascades to everything the project owns, including its
// event log (events.project_id cascades). Before the cascade, one durable
// project.deleted record is appended to the hash-chained audit trail —
// audit_records has no cascading FK, so that record (and the chain it
// hangs from) survives the project it describes. It refuses to delete
// nothing itself; callers guard the instance's last project.
func (s *Store) DeleteProject(ctx context.Context, slug string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete project: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var p Project
	var orgID *string
	if err := tx.QueryRow(ctx, `SELECT `+projectColumns+`, organization_id FROM projects WHERE slug = $1 FOR UPDATE`, slug).
		Scan(&p.ID, &p.Slug, &p.Name, &p.DefaultProviderID, &p.BrandColor, &p.BrandName, &p.CreatedAt, &orgID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("read project for deletion: %w", err)
	}
	if _, err := AppendAuditRecordTx(ctx, tx, AuditRecordInput{
		OrganizationID: orgID,
		ProjectID:      &p.ID,
		Action:         "project.deleted",
		ResourceType:   "project",
		ResourceID:     p.ID,
		Details:        json.RawMessage(`{"slug":"` + p.Slug + `"}`),
	}); err != nil {
		return fmt.Errorf("audit project deletion: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM projects WHERE slug = $1`, slug); err != nil {
		return fmt.Errorf("delete project: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit delete project: %w", err)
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

// TrackingSettings is the project's tracking controls (each kind of
// collection is an explicit opt-in) plus its custom tracking domain and
// verification state. Enabled is the master switch, true when Open or Click
// is on.
type TrackingSettings struct {
	Enabled        bool
	Open           bool
	Click          bool
	Plaintext      bool
	Metadata       bool
	RequireConsent bool
	Domain         *string
	Status         string
	CheckedAt      *time.Time
}

// TrackingFlags are the writable collection controls. Plaintext and
// Metadata only take effect while there is something to collect (Open or
// Click); with both off they are stored off.
type TrackingFlags struct {
	Open           bool
	Click          bool
	Plaintext      bool
	Metadata       bool
	RequireConsent bool
}

// TrackingEnabled reports the project's tracking opt-in. It defaults to
// false (privacy by default) until an operator enables it.
func (s *Store) TrackingEnabled(ctx context.Context, projectID string) (bool, error) {
	ts, err := s.TrackingSettings(ctx, projectID)
	if err != nil {
		return false, err
	}
	return ts.Enabled, nil
}

func (s *Store) TrackingSettings(ctx context.Context, projectID string) (TrackingSettings, error) {
	var ts TrackingSettings
	err := s.db.QueryRow(ctx, `SELECT tracking_enabled, tracking_open, tracking_click, tracking_plaintext, tracking_metadata, tracking_require_consent, tracking_domain, tracking_domain_status, tracking_domain_checked_at FROM projects WHERE id = $1`, projectID).
		Scan(&ts.Enabled, &ts.Open, &ts.Click, &ts.Plaintext, &ts.Metadata, &ts.RequireConsent, &ts.Domain, &ts.Status, &ts.CheckedAt)
	if err == pgx.ErrNoRows {
		return TrackingSettings{}, ErrNotFound
	}
	if err != nil {
		return TrackingSettings{}, fmt.Errorf("read tracking setting: %w", err)
	}
	return ts, nil
}

// SetTrackingEnabled is the legacy all-or-nothing switch: true turns on
// open, click and metadata collection, false turns every flag off.
func (s *Store) SetTrackingEnabled(ctx context.Context, projectID string, enabled bool, actor EventActor) error {
	return s.SetTrackingFlags(ctx, projectID, TrackingFlags{Open: enabled, Click: enabled, Metadata: enabled}, actor)
}

// SetTrackingFlags stores the collection controls in one transaction.
// tracking_enabled mirrors Open || Click; when neither is on, Plaintext and
// Metadata are cleared so no dormant collection flags survive.
func (s *Store) SetTrackingFlags(ctx context.Context, projectID string, flags TrackingFlags, actor EventActor) error {
	if !flags.Open && !flags.Click {
		flags.Plaintext = false
		flags.Metadata = false
	}
	enabled := flags.Open || flags.Click
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin set tracking flags: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `
		UPDATE projects SET tracking_enabled = $2, tracking_open = $3, tracking_click = $4,
			tracking_plaintext = $5, tracking_metadata = $6, tracking_require_consent = $7
		WHERE id = $1`, projectID, enabled, flags.Open, flags.Click, flags.Plaintext, flags.Metadata, flags.RequireConsent)
	if err != nil {
		return fmt.Errorf("set tracking flags: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "settings.tracking_changed", "project", projectID, map[string]any{
		"tracking_enabled":         enabled,
		"tracking_open":            flags.Open,
		"tracking_click":           flags.Click,
		"tracking_plaintext":       flags.Plaintext,
		"tracking_metadata":        flags.Metadata,
		"tracking_require_consent": flags.RequireConsent,
	}, actor); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit set tracking flags: %w", err)
	}
	return nil
}

// SetTrackingDomain saves the project's custom tracking domain. A nil
// domain clears it (status unset); a new domain starts pending with no
// check time, while re-saving the same domain keeps its verification.
func (s *Store) SetTrackingDomain(ctx context.Context, projectID string, domain *string, actor EventActor) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin set tracking domain: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `
		UPDATE projects SET
			tracking_domain = $2::text,
			tracking_domain_status = CASE
				WHEN $2::text IS NULL THEN 'unset'
				WHEN tracking_domain IS NOT DISTINCT FROM $2::text THEN tracking_domain_status
				ELSE 'pending' END,
			tracking_domain_checked_at = CASE
				WHEN $2::text IS NULL OR tracking_domain IS DISTINCT FROM $2::text THEN NULL
				ELSE tracking_domain_checked_at END
		WHERE id = $1`, projectID, domain)
	if err != nil {
		return fmt.Errorf("set tracking domain: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	var domainValue any
	if domain != nil {
		domainValue = *domain
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "settings.tracking_changed", "project", projectID, map[string]any{
		"tracking_domain": domainValue,
	}, actor); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit set tracking domain: %w", err)
	}
	return nil
}

// MarkTrackingDomainChecked persists a verification outcome (verified or
// failed) with its check time, like MarkDomainChecked for sending domains.
func (s *Store) MarkTrackingDomainChecked(ctx context.Context, projectID, status string) error {
	tag, err := s.db.Exec(ctx, `UPDATE projects SET tracking_domain_status = $2, tracking_domain_checked_at = now() WHERE id = $1`, projectID, status)
	if err != nil {
		return fmt.Errorf("mark tracking domain checked: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
