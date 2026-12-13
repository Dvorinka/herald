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
	rows, err := s.db.Query(ctx, `SELECT o.id, o.name, m.role, o.created_at FROM organizations o JOIN organization_memberships m ON m.organization_id = o.id WHERE m.user_id = $1 ORDER BY o.created_at, o.id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list organizations: %w", err)
	}
	defer rows.Close()
	var out []Organization
	for rows.Next() {
		var o Organization
		if err := rows.Scan(&o.ID, &o.Name, &o.Role, &o.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// OrganizationForUser returns ErrNotFound for unknown and foreign orgs alike.
func (s *Store) OrganizationForUser(ctx context.Context, userID, orgID string) (Organization, error) {
	var o Organization
	err := s.db.QueryRow(ctx, `SELECT o.id, o.name, m.role, o.created_at FROM organizations o JOIN organization_memberships m ON m.organization_id = o.id WHERE m.user_id = $1 AND o.id = $2`, userID, orgID).Scan(&o.ID, &o.Name, &o.Role, &o.CreatedAt)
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

// AddOrganizationMember adds an existing user (found by email) to an org.
// Caller must be owner/admin; granting owner is owner-only, enforced in SQL role check by handler via OrgRole.
func (s *Store) AddOrganizationMember(ctx context.Context, orgID, targetUserID, role string) error {
	err := s.db.QueryRow(ctx, `INSERT INTO organization_memberships (organization_id, user_id, role) VALUES ($1,$2,$3) ON CONFLICT (organization_id,user_id) DO UPDATE SET role = EXCLUDED.role RETURNING true`, orgID, targetUserID, role).Scan(new(bool))
	if isUniqueViolation(err) {
		return ErrExists
	}
	if err != nil {
		return fmt.Errorf("add organization member: %w", err)
	}
	return nil
}

func (s *Store) RemoveOrganizationMember(ctx context.Context, orgID, targetUserID string) error {
	ct, err := s.db.Exec(ctx, `DELETE FROM organization_memberships WHERE organization_id=$1 AND user_id=$2`, orgID, targetUserID)
	if err != nil {
		return fmt.Errorf("remove organization member: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
func (s *Store) CountOrganizationOwners(ctx context.Context, orgID string) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `SELECT count(*) FROM organization_memberships WHERE organization_id=$1 AND role='owner'`, orgID).Scan(&n)
	return n, err
}

// AssignProjectToOrganization groups a project the user belongs to into an
// org the user belongs to. ErrNotFound when either side is foreign/unknown.
func (s *Store) AssignProjectToOrganization(ctx context.Context, userID, orgID, projectID string) error {
	ct, err := s.db.Exec(ctx, `UPDATE projects p SET organization_id = $3 WHERE p.id = $1 AND EXISTS (SELECT 1 FROM project_memberships m WHERE m.project_id = p.id AND m.user_id = $2) AND EXISTS (SELECT 1 FROM organization_memberships om WHERE om.organization_id = $3 AND om.user_id = $2)`, projectID, userID, orgID)
	if err != nil {
		return fmt.Errorf("assign project: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) UnassignProjectFromOrganization(ctx context.Context, userID, orgID, projectID string) error {
	ct, err := s.db.Exec(ctx, `UPDATE projects p SET organization_id = NULL WHERE p.id = $1 AND p.organization_id = $3 AND EXISTS (SELECT 1 FROM project_memberships m WHERE m.project_id = p.id AND m.user_id = $2)`, projectID, userID, orgID)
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
