package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
)

// ErrLastOwner means the change would leave a project without any owner.
var ErrLastOwner = errors.New("last owner")

// Member is one user's membership in a project, resolved with their name
// and email for the dashboard list.
type Member struct {
	UserID    string
	Name      string
	Email     string
	Role      string
	CreatedAt time.Time
}

// Invite is a pending (or settled) invitation. TokenHash is set only
// inside the store; handlers never expose it.
type Invite struct {
	ID         string
	ProjectID  string
	Email      string
	Role       string
	TokenHash  []byte
	InvitedBy  string
	ExpiresAt  time.Time
	AcceptedAt *time.Time
	RevokedAt  *time.Time
	CreatedAt  time.Time
}

const inviteColumns = `id, project_id, email, role, token_hash, invited_by, expires_at, accepted_at, revoked_at, created_at`

func scanInvite(row pgx.Row) (Invite, error) {
	var inv Invite
	err := row.Scan(&inv.ID, &inv.ProjectID, &inv.Email, &inv.Role, &inv.TokenHash, &inv.InvitedBy,
		&inv.ExpiresAt, &inv.AcceptedAt, &inv.RevokedAt, &inv.CreatedAt)
	return inv, err
}

// ListMembers returns a project's members, oldest membership first.
func (s *Store) ListMembers(ctx context.Context, projectID string) ([]Member, error) {
	rows, err := s.db.Query(ctx, `
		SELECT m.user_id, u.name, u.email, m.role, m.created_at
		FROM project_memberships m JOIN users u ON u.id = m.user_id
		WHERE m.project_id = $1
		ORDER BY m.created_at, m.user_id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list members: %w", err)
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		var m Member
		if err := rows.Scan(&m.UserID, &m.Name, &m.Email, &m.Role, &m.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan member: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// MembershipRole returns the user's role in the project, or ErrNotFound
// when they are not a member.
func (s *Store) MembershipRole(ctx context.Context, projectID, userID string) (string, error) {
	var role string
	err := s.db.QueryRow(ctx, `SELECT role FROM project_memberships WHERE project_id = $1 AND user_id = $2`,
		projectID, userID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("membership role: %w", err)
	}
	return role, nil
}

// ProjectMemberByEmail returns the member user id for an email in the
// project, if one is already a member.
func (s *Store) ProjectMemberByEmail(ctx context.Context, projectID, email string) (string, bool, error) {
	var userID string
	err := s.db.QueryRow(ctx, `
		SELECT m.user_id FROM project_memberships m JOIN users u ON u.id = m.user_id
		WHERE m.project_id = $1 AND lower(u.email) = lower($2)`, projectID, strings.TrimSpace(email)).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("member by email: %w", err)
	}
	return userID, true, nil
}

// CountOwners counts a project's owners.
func (s *Store) CountOwners(ctx context.Context, projectID string) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `SELECT count(*) FROM project_memberships WHERE project_id = $1 AND role = 'owner'`,
		projectID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count owners: %w", err)
	}
	return n, nil
}

// CreateInvite stores a pending invite and its member.invited audit event
// in one transaction. Expired pending invites for the same email are
// revoked first so they free the one-pending-invite-per-email slot.
// ErrExists means a still-valid pending invite already exists.
func (s *Store) CreateInvite(ctx context.Context, projectID, email, role, invitedBy string, tokenHash []byte, expiresAt time.Time, actor EventActor) (Invite, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Invite{}, fmt.Errorf("begin create invite: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
		UPDATE project_invites SET revoked_at = now()
		WHERE project_id = $1 AND lower(email) = lower($2)
		  AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at <= now()`, projectID, email); err != nil {
		return Invite{}, fmt.Errorf("expire stale invites: %w", err)
	}
	inv := Invite{ID: id.New("inv"), ProjectID: projectID, Email: email, Role: role,
		TokenHash: tokenHash, InvitedBy: invitedBy, ExpiresAt: expiresAt}
	err = tx.QueryRow(ctx, `
		INSERT INTO project_invites (id, project_id, email, role, token_hash, invited_by, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING created_at`, inv.ID, inv.ProjectID, inv.Email, inv.Role, inv.TokenHash, inv.InvitedBy, inv.ExpiresAt,
	).Scan(&inv.CreatedAt)
	if isUniqueViolation(err) {
		return Invite{}, ErrExists
	}
	if err != nil {
		return Invite{}, fmt.Errorf("create invite: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "member.invited", "project_invite", inv.ID, map[string]any{
		"email": inv.Email, "role": inv.Role, "invited_by": invitedBy,
	}, actor); err != nil {
		return Invite{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Invite{}, fmt.Errorf("commit create invite: %w", err)
	}
	return inv, nil
}

// ListPendingInvites returns invites that can still be accepted: not
// accepted, not revoked and not expired, oldest first.
func (s *Store) ListPendingInvites(ctx context.Context, projectID string) ([]Invite, error) {
	rows, err := s.db.Query(ctx, `
		SELECT `+inviteColumns+`
		FROM project_invites
		WHERE project_id = $1 AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > now()
		ORDER BY created_at, id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list invites: %w", err)
	}
	defer rows.Close()
	var out []Invite
	for rows.Next() {
		inv, err := scanInvite(rows)
		if err != nil {
			return nil, fmt.Errorf("scan invite: %w", err)
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

// InviteByTokenHash finds an invite by its token hash. The caller decides
// whether the row is still acceptable; every unacceptable state answers
// the same way so the endpoint is not an oracle.
func (s *Store) InviteByTokenHash(ctx context.Context, tokenHash []byte) (Invite, error) {
	inv, err := scanInvite(s.db.QueryRow(ctx, `SELECT `+inviteColumns+` FROM project_invites WHERE token_hash = $1`, tokenHash))
	if errors.Is(err, pgx.ErrNoRows) {
		return Invite{}, ErrNotFound
	}
	if err != nil {
		return Invite{}, fmt.Errorf("invite by token: %w", err)
	}
	return inv, nil
}

// RevokeInvite revokes a pending invite and records member.invite_revoked
// in the same transaction. Anything not pending in this project is
// ErrNotFound.
func (s *Store) RevokeInvite(ctx context.Context, projectID, inviteID string, actor EventActor) (Invite, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Invite{}, fmt.Errorf("begin revoke invite: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	inv, err := scanInvite(tx.QueryRow(ctx, `
		UPDATE project_invites SET revoked_at = now()
		WHERE id = $1 AND project_id = $2
		  AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > now()
		RETURNING `+inviteColumns, inviteID, projectID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Invite{}, ErrNotFound
	}
	if err != nil {
		return Invite{}, fmt.Errorf("revoke invite: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "member.invite_revoked", "project_invite", inv.ID, map[string]any{
		"email": inv.Email, "role": inv.Role,
	}, actor); err != nil {
		return Invite{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Invite{}, fmt.Errorf("commit revoke invite: %w", err)
	}
	return inv, nil
}

// AcceptInvite settles a pending invite in one transaction: it re-checks
// the invite under a row lock (unknown, accepted, revoked or expired is
// ErrNotFound), creates the user when newUser is given (ErrExists when
// the email already has an account) or joins existingUserID, grants the
// membership and records member.joined. Joining a user who is already a
// member is idempotent — the invite is still marked accepted.
func (s *Store) AcceptInvite(ctx context.Context, inviteID, existingUserID string, newUser *User, actorIP string) (User, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return User{}, fmt.Errorf("begin accept invite: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	inv, err := scanInvite(tx.QueryRow(ctx, `
		SELECT `+inviteColumns+` FROM project_invites WHERE id = $1 FOR UPDATE`, inviteID))
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("lock invite: %w", err)
	}
	if inv.AcceptedAt != nil || inv.RevokedAt != nil || !inv.ExpiresAt.After(time.Now()) {
		return User{}, ErrNotFound
	}
	var u User
	if existingUserID != "" {
		u, err = scanUser(tx.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE id = $1`, existingUserID))
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, ErrNotFound
		}
		if err != nil {
			return User{}, fmt.Errorf("load invitee user: %w", err)
		}
	} else {
		u = *newUser
		u.ID = id.New("usr")
		u.Email = strings.ToLower(strings.TrimSpace(u.Email))
		err = tx.QueryRow(ctx, `
			INSERT INTO users (id, name, email, password_hash)
			VALUES ($1, $2, $3, $4)
			RETURNING created_at`, u.ID, u.Name, u.Email, u.PasswordHash).Scan(&u.CreatedAt)
		if isUniqueViolation(err) {
			return User{}, ErrExists
		}
		if err != nil {
			return User{}, fmt.Errorf("create invitee user: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO project_memberships (project_id, user_id, role)
		VALUES ($1, $2, $3)`, inv.ProjectID, u.ID, inv.Role); err != nil && !isUniqueViolation(err) {
		return User{}, fmt.Errorf("grant invite membership: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE project_invites SET accepted_at = now() WHERE id = $1`, inviteID); err != nil {
		return User{}, fmt.Errorf("mark invite accepted: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, inv.ProjectID, "member.joined", "user", u.ID, map[string]any{
		"email": u.Email, "role": inv.Role, "invite_id": inviteID,
	}, EventActor{UserID: u.ID, IP: actorIP}); err != nil {
		return User{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return User{}, fmt.Errorf("commit accept invite: %w", err)
	}
	return u, nil
}

// lockMembers serializes membership changes per project so the
// last-owner check inside SetMemberRole and RemoveMember cannot race two
// concurrent demotions of the only owners past each other.
func lockMembers(ctx context.Context, tx pgx.Tx, projectID string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('herald.members:' || $1))`, projectID); err != nil {
		return fmt.Errorf("lock members: %w", err)
	}
	return nil
}

func countOwnersTx(ctx context.Context, tx pgx.Tx, projectID string) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM project_memberships WHERE project_id = $1 AND role = 'owner'`, projectID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count owners: %w", err)
	}
	return n, nil
}

// SetMemberRole changes a member's role and records member.role_changed in
// the same transaction. ErrNotFound when the user is not a member;
// ErrLastOwner when the change would demote the project's only owner.
func (s *Store) SetMemberRole(ctx context.Context, projectID, userID, email, role string, actor EventActor) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin set member role: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockMembers(ctx, tx, projectID); err != nil {
		return err
	}
	var current string
	err = tx.QueryRow(ctx, `SELECT role FROM project_memberships WHERE project_id = $1 AND user_id = $2`,
		projectID, userID).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("read member role: %w", err)
	}
	if current == role {
		return nil
	}
	if current == "owner" {
		owners, err := countOwnersTx(ctx, tx, projectID)
		if err != nil {
			return err
		}
		if owners <= 1 {
			return ErrLastOwner
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE project_memberships SET role = $3 WHERE project_id = $1 AND user_id = $2`,
		projectID, userID, role); err != nil {
		return fmt.Errorf("set member role: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "member.role_changed", "user", userID, map[string]any{
		"email": email, "from_role": current, "to_role": role,
	}, actor); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit set member role: %w", err)
	}
	return nil
}

// RemoveMember deletes a membership and records member.removed in the same
// transaction. The user account and other memberships are untouched.
// ErrNotFound when the user is not a member; ErrLastOwner when the
// removal would take the project's only owner.
func (s *Store) RemoveMember(ctx context.Context, projectID, userID, email string, actor EventActor) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin remove member: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockMembers(ctx, tx, projectID); err != nil {
		return err
	}
	var current string
	err = tx.QueryRow(ctx, `SELECT role FROM project_memberships WHERE project_id = $1 AND user_id = $2`,
		projectID, userID).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("read member role: %w", err)
	}
	if current == "owner" {
		owners, err := countOwnersTx(ctx, tx, projectID)
		if err != nil {
			return err
		}
		if owners <= 1 {
			return ErrLastOwner
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM project_memberships WHERE project_id = $1 AND user_id = $2`,
		projectID, userID); err != nil {
		return fmt.Errorf("remove member: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "member.removed", "user", userID, map[string]any{
		"email": email, "role": current,
	}, actor); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit remove member: %w", err)
	}
	return nil
}
