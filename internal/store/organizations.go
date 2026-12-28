package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
)

type Organization struct {
	ID        string
	Name      string
	Role      string
	CreatedAt time.Time
	// MonthlyMessageLimit caps live-mode emails accepted per
	// calendar month across the org's projects; 0 = unlimited.
	MonthlyMessageLimit int
}

type OrganizationMember struct {
	UserID   string
	Name     string
	Email    string
	Role     string
	JoinedAt time.Time
}

var ErrOrgForbidden = errors.New("organization forbidden")

// CreateOrganization makes an organization and its creator's owner membership.
func (s *Store) CreateOrganization(ctx context.Context, userID, name string) (Organization, error) {
	org := Organization{ID: id.New("org"), Name: name, Role: "owner"}
	err := s.db.QueryRow(ctx, `
		WITH o AS (INSERT INTO organizations (id, name) VALUES ($1, $2) RETURNING created_at)
		INSERT INTO organization_memberships (organization_id, user_id, role)
		SELECT $1, $3, 'owner' FROM o RETURNING (SELECT created_at FROM o)`, org.ID, name, userID).Scan(&org.CreatedAt)
	if err != nil {
		return Organization{}, fmt.Errorf("create organization: %w", err)
	}
	return org, nil
}

func (s *Store) ListOrganizationsForUser(ctx context.Context, userID string) ([]Organization, error) {
	rows, err := s.db.Query(ctx, `SELECT o.id, o.name, m.role, o.created_at, o.monthly_message_limit FROM organizations o JOIN organization_memberships m ON m.organization_id = o.id WHERE m.user_id = $1 ORDER BY o.created_at, o.id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list organizations: %w", err)
	}
	defer rows.Close()
	var out []Organization
	for rows.Next() {
		var o Organization
		if err := rows.Scan(&o.ID, &o.Name, &o.Role, &o.CreatedAt, &o.MonthlyMessageLimit); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// OrganizationForUser returns ErrNotFound for unknown and foreign orgs alike.
func (s *Store) OrganizationForUser(ctx context.Context, userID, orgID string) (Organization, error) {
	var o Organization
	err := s.db.QueryRow(ctx, `SELECT o.id, o.name, m.role, o.created_at, o.monthly_message_limit FROM organizations o JOIN organization_memberships m ON m.organization_id = o.id WHERE m.user_id = $1 AND o.id = $2`, userID, orgID).Scan(&o.ID, &o.Name, &o.Role, &o.CreatedAt, &o.MonthlyMessageLimit)
	if errors.Is(err, pgx.ErrNoRows) {
		return Organization{}, ErrNotFound
	}
	if err != nil {
		return Organization{}, fmt.Errorf("read organization: %w", err)
	}
	return o, nil
}

func (s *Store) ListOrganizationMembers(ctx context.Context, userID, orgID string) ([]OrganizationMember, error) {
	if _, err := s.OrganizationForUser(ctx, userID, orgID); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `SELECT u.id, u.name, u.email, m.role, m.created_at FROM organization_memberships m JOIN users u ON u.id = m.user_id WHERE m.organization_id = $1 ORDER BY m.created_at, u.id`, orgID)
	if err != nil {
		return nil, fmt.Errorf("list organization members: %w", err)
	}
	defer rows.Close()
	var out []OrganizationMember
	for rows.Next() {
		var m OrganizationMember
		if err := rows.Scan(&m.UserID, &m.Name, &m.Email, &m.Role, &m.JoinedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// lockOrgMembers locks the organization row first (serializing against
// concurrent inserts under Read Committed) and then locks every membership
// row of the org so role changes and removals are one atomic decision.
func lockOrgMembers(ctx context.Context, tx pgx.Tx, orgID string) (map[string]string, error) {
	var lockedID string
	if err := tx.QueryRow(ctx, `SELECT id FROM organizations WHERE id = $1 FOR UPDATE`, orgID).Scan(&lockedID); errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, fmt.Errorf("lock organization: %w", err)
	}
	rows, err := tx.Query(ctx, `SELECT user_id, role FROM organization_memberships WHERE organization_id = $1 FOR UPDATE`, orgID)
	if err != nil {
		return nil, fmt.Errorf("lock organization members: %w", err)
	}
	defer rows.Close()
	roles := map[string]string{}
	for rows.Next() {
		var uid, role string
		if err := rows.Scan(&uid, &role); err != nil {
			return nil, err
		}
		roles[uid] = role
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return roles, nil
}

func orgOwnerCount(roles map[string]string) int {
	n := 0
	for _, r := range roles {
		if r == "owner" {
			n++
		}
	}
	return n
}

// AddOrganizationMember adds or re-roles an existing user in an org.
// Caller must be owner/admin; granting owner and demoting an owner are
// owner-only; demoting the last remaining owner is ErrLastOwner. The
// whole decision runs under a FOR UPDATE lock on the org's memberships.
func (s *Store) AddOrganizationMember(ctx context.Context, orgID, callerUserID, _ string, targetUserID, role string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin add organization member: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	roles, err := lockOrgMembers(ctx, tx, orgID)
	if err != nil {
		return err
	}
	caller, ok := roles[callerUserID]
	if !ok {
		return ErrOrgForbidden
	}
	if caller != "owner" && caller != "admin" {
		return ErrOrgForbidden
	}
	if role == "owner" && caller != "owner" {
		return ErrOrgForbidden
	}
	if current, exists := roles[targetUserID]; exists && current == "owner" && role != "owner" {
		if caller != "owner" {
			return ErrOrgForbidden
		}
		if orgOwnerCount(roles) <= 1 {
			return ErrLastOwner
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO organization_memberships (organization_id, user_id, role) VALUES ($1,$2,$3) ON CONFLICT (organization_id,user_id) DO UPDATE SET role = EXCLUDED.role`, orgID, targetUserID, role); err != nil {
		if isUniqueViolation(err) {
			return ErrExists
		}
		return fmt.Errorf("add organization member: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit add organization member: %w", err)
	}
	return nil
}

// RemoveOrganizationMember removes a user from an org under the same
// membership lock as AddOrganizationMember. Only owners may remove an
// owner, and the last remaining owner can never be removed.
func (s *Store) RemoveOrganizationMember(ctx context.Context, orgID, callerUserID, _ string, targetUserID string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin remove organization member: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	roles, err := lockOrgMembers(ctx, tx, orgID)
	if err != nil {
		return err
	}
	caller, ok := roles[callerUserID]
	if !ok {
		return ErrOrgForbidden
	}
	if caller != "owner" && caller != "admin" {
		return ErrOrgForbidden
	}
	current, exists := roles[targetUserID]
	if !exists {
		return ErrNotFound
	}
	if current == "owner" {
		if caller != "owner" {
			return ErrOrgForbidden
		}
		if orgOwnerCount(roles) <= 1 {
			return ErrLastOwner
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM organization_memberships WHERE organization_id=$1 AND user_id=$2`, orgID, targetUserID); err != nil {
		return fmt.Errorf("remove organization member: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit remove organization member: %w", err)
	}
	return nil
}
func (s *Store) CountOrganizationOwners(ctx context.Context, orgID string) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `SELECT count(*) FROM organization_memberships WHERE organization_id=$1 AND role='owner'`, orgID).Scan(&n)
	return n, err
}

// AssignProjectToOrganization groups a project the user belongs to into an
// org the user belongs to. Both memberships must be owner/admin: a mere
// project viewer/developer or org member cannot group projects.
// ErrNotFound when either side is foreign/unknown or under-privileged.
func (s *Store) AssignProjectToOrganization(ctx context.Context, userID, orgID, projectID string) error {
	ct, err := s.db.Exec(ctx, `UPDATE projects p SET organization_id = $3 WHERE p.id = $1 AND (p.organization_id IS NULL OR p.organization_id = $3) AND EXISTS (SELECT 1 FROM project_memberships m WHERE m.project_id = p.id AND m.user_id = $2 AND m.role IN ('owner', 'admin')) AND EXISTS (SELECT 1 FROM organization_memberships om WHERE om.organization_id = $3 AND om.user_id = $2 AND om.role IN ('owner', 'admin'))`, projectID, userID, orgID)
	if err != nil {
		return fmt.Errorf("assign project: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) UnassignProjectFromOrganization(ctx context.Context, userID, orgID, projectID string) error {
	ct, err := s.db.Exec(ctx, `UPDATE projects p SET organization_id = NULL WHERE p.id = $1 AND p.organization_id = $3 AND EXISTS (SELECT 1 FROM project_memberships m WHERE m.project_id = p.id AND m.user_id = $2 AND m.role IN ('owner', 'admin')) AND EXISTS (SELECT 1 FROM organization_memberships om WHERE om.organization_id = $3 AND om.user_id = $2 AND om.role IN ('owner', 'admin'))`, projectID, userID, orgID)
	if err != nil {
		return fmt.Errorf("unassign project: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ListOrganizationProjects(ctx context.Context, userID, orgID string) ([]Project, error) {
	if _, err := s.OrganizationForUser(ctx, userID, orgID); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `SELECT `+projectColumns+` FROM projects WHERE organization_id = $1 ORDER BY created_at, slug`, orgID)
	if err != nil {
		return nil, fmt.Errorf("list organization projects: %w", err)
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SetOrganizationMonthlyLimit replaces an organization's monthly
// live-message quota (0 = unlimited). Callers enforce the
// owner/admin role check.
func (s *Store) SetOrganizationMonthlyLimit(ctx context.Context, orgID string, limit int) error {
	if limit < 0 {
		return fmt.Errorf("monthly message limit must not be negative")
	}
	_, err := s.db.Exec(ctx, `UPDATE organizations SET monthly_message_limit = $2 WHERE id = $1`, orgID, limit)
	if err != nil {
		return fmt.Errorf("set organization monthly limit: %w", err)
	}
	return nil
}

// OrgQuotaExceeded reports whether the project's organization has a
// monthly message limit and this calendar month's live-mode sends
// across its projects have reached it. Projects without an
// organization or with a zero limit never exceed. The count check
// runs before the email insert (separately), so concurrent sends
// can overshoot slightly — documented soft enforcement.
func (s *Store) OrgQuotaExceeded(ctx context.Context, projectID string) (bool, error) {
	usage, err := s.OrganizationUsage(ctx, projectID)
	return usage.Limit != nil && usage.Used >= *usage.Limit, err
}

// OrganizationUsage is shared by the send gates and the spending view.
func (s *Store) OrganizationUsage(ctx context.Context, projectID string) (OrgMonthlyUsage, error) {
	return organizationUsage(ctx, s.db, projectID)
}

func organizationUsage(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, projectID string) (OrgMonthlyUsage, error) {
	var usage OrgMonthlyUsage
	// Read the limit first. The default is 0 (unlimited), which is the
	// common case: skipping the COUNT(*) subquery entirely on every
	// send-accept is the single largest accept-path win when no quota is
	// configured. The count only runs when a limit is actually set.
	var limit int
	err := db.QueryRow(ctx, `
		SELECT o.monthly_message_limit
		FROM projects p
		JOIN organizations o ON o.id = p.organization_id
		WHERE p.id = $1`, projectID).Scan(&limit)
	if errors.Is(err, pgx.ErrNoRows) {
		return usage, nil
	}
	if err != nil {
		return usage, fmt.Errorf("read organization quota limit: %w", err)
	}
	if limit <= 0 {
		return usage, nil
	}
	var count int
	err = db.QueryRow(ctx, `
		SELECT count(*) FROM emails e
		JOIN projects p2 ON p2.id = e.project_id
		JOIN projects p ON p.id = $1
		WHERE p2.organization_id = p.organization_id AND e.mode = 'live'
		  AND e.created_at >= date_trunc('month', now(), 'UTC')`, projectID).Scan(&count)
	if err != nil {
		return usage, fmt.Errorf("count organization monthly emails: %w", err)
	}
	return OrgMonthlyUsage{Limit: &limit, Used: count}, nil
}
