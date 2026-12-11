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

type User struct {
	ID           string
	Name         string
	Email        string
	PasswordHash string
	CreatedAt    time.Time
}

type Session struct {
	ID         string
	UserID     string
	TokenHash  []byte
	CSRFHash   []byte
	CreatedAt  time.Time
	ExpiresAt  time.Time
	LastSeenAt *time.Time
	RevokedAt  *time.Time
}

type Membership struct {
	ProjectID        string
	ProjectSlug      string
	ProjectName      string
	Role             string
	Domains          int
	ProjectCreatedAt time.Time
	JoinedAt         time.Time
}

func scanUser(row pgx.Row) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Name, &u.Email, &u.PasswordHash, &u.CreatedAt)
	return u, err
}

const userColumns = `id, name, email, password_hash, created_at`

// HasUsers reports whether the instance already has an account, which is
// what closes the unauthenticated bootstrap.
func (s *Store) HasUsers(ctx context.Context) (bool, error) {
	var exists bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users)`).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("count users: %w", err)
	}
	return exists, nil
}

// HasProjects reports whether the instance already has a project. A v0.1
// deployment bootstrapped by `herald init` has one before it has any users,
// which is what makes bootstrap demand the project's admin API key.
func (s *Store) HasProjects(ctx context.Context) (bool, error) {
	var exists bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM projects)`).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("count projects: %w", err)
	}
	return exists, nil
}

// BootstrapUser creates the first account, and its owner membership when
// ownerProjectID names a project, in one transaction. The advisory lock
// serializes racing first-run calls so two bootstraps cannot both pass the
// empty-users check. ErrExists means a user got there first.
func (s *Store) BootstrapUser(ctx context.Context, name, email, passwordHash, ownerProjectID string) (User, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return User{}, fmt.Errorf("begin bootstrap: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('herald.bootstrap'))`); err != nil {
		return User{}, fmt.Errorf("lock bootstrap: %w", err)
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users)`).Scan(&exists); err != nil {
		return User{}, fmt.Errorf("count users: %w", err)
	}
	if exists {
		return User{}, ErrExists
	}
	u := User{ID: id.New("usr"), Name: strings.TrimSpace(name), Email: strings.ToLower(strings.TrimSpace(email)), PasswordHash: passwordHash}
	err = tx.QueryRow(ctx, `
		INSERT INTO users (id, name, email, password_hash)
		VALUES ($1, $2, $3, $4)
		RETURNING created_at`, u.ID, u.Name, u.Email, u.PasswordHash,
	).Scan(&u.CreatedAt)
	if isUniqueViolation(err) {
		return User{}, ErrExists
	}
	if err != nil {
		return User{}, fmt.Errorf("create user: %w", err)
	}
	if ownerProjectID != "" {
		if _, err := tx.Exec(ctx, `
			INSERT INTO project_memberships (project_id, user_id, role)
			VALUES ($1, $2, 'owner')`, ownerProjectID, u.ID); err != nil {
			return User{}, fmt.Errorf("grant owner membership: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return User{}, fmt.Errorf("commit bootstrap: %w", err)
	}
	return u, nil
}

// UserByEmail finds the account for login. Unknown emails are ErrNotFound;
// callers answer the same as a wrong password so the endpoint does not
// enumerate accounts.
func (s *Store) UserByEmail(ctx context.Context, email string) (User, error) {
	u, err := scanUser(s.db.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE email = $1`, strings.ToLower(strings.TrimSpace(email))))
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("user by email: %w", err)
	}
	return u, nil
}

// UserByID reloads the account behind a session.
func (s *Store) UserByID(ctx context.Context, userID string) (User, error) {
	u, err := scanUser(s.db.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE id = $1`, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("user by id: %w", err)
	}
	return u, nil
}

// CreateSession stores only the token hashes and returns the row; both
// tokens go to cookies and are never persisted.
func (s *Store) CreateSession(ctx context.Context, userID string, tokenHash, csrfHash []byte, expiresAt time.Time) (Session, error) {
	sess := Session{ID: id.New("ses"), UserID: userID, TokenHash: tokenHash, CSRFHash: csrfHash, ExpiresAt: expiresAt}
	err := s.db.QueryRow(ctx, `
		INSERT INTO sessions (id, user_id, token_hash, csrf_hash, expires_at)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING created_at`, sess.ID, sess.UserID, sess.TokenHash, sess.CSRFHash, sess.ExpiresAt,
	).Scan(&sess.CreatedAt)
	if err != nil {
		return Session{}, fmt.Errorf("create session: %w", err)
	}
	return sess, nil
}

// SessionByTokenHash resolves a live session cookie to its user. Expired and
// revoked sessions are ErrNotFound; the caller treats them as signed out.
func (s *Store) SessionByTokenHash(ctx context.Context, tokenHash []byte) (Session, User, error) {
	var sess Session
	var u User
	err := s.db.QueryRow(ctx, `
		SELECT s.id, s.user_id, s.token_hash, s.csrf_hash, s.created_at, s.expires_at, s.last_seen_at, s.revoked_at,
		       u.id, u.name, u.email, u.password_hash, u.created_at
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.revoked_at IS NULL AND s.expires_at > now()`, tokenHash,
	).Scan(&sess.ID, &sess.UserID, &sess.TokenHash, &sess.CSRFHash, &sess.CreatedAt, &sess.ExpiresAt, &sess.LastSeenAt, &sess.RevokedAt,
		&u.ID, &u.Name, &u.Email, &u.PasswordHash, &u.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, User{}, ErrNotFound
	}
	if err != nil {
		return Session{}, User{}, fmt.Errorf("session by token: %w", err)
	}
	// A write per request is wasted work; minute precision is plenty.
	if sess.LastSeenAt == nil || time.Since(*sess.LastSeenAt) > time.Minute {
		if _, err := s.db.Exec(ctx, `UPDATE sessions SET last_seen_at = now() WHERE id = $1`, sess.ID); err != nil {
			return Session{}, User{}, fmt.Errorf("mark session used: %w", err)
		}
	}
	return sess, u, nil
}

// RevokeSession signs one session out. It never deletes the audit row.
func (s *Store) RevokeSession(ctx context.Context, sessionID string) error {
	tag, err := s.db.Exec(ctx, `UPDATE sessions SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL`, sessionID)
	if err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// AddMembership grants a user a role in a project. The first owner is added
// by hand or by a later invite flow; nothing here is reachable unauthenticated.
func (s *Store) AddMembership(ctx context.Context, projectID, userID, role string) error {
	_, err := s.db.Exec(ctx, `
		INSERT INTO project_memberships (project_id, user_id, role)
		VALUES ($1, $2, $3)`, projectID, userID, role)
	if isUniqueViolation(err) {
		return ErrExists
	}
	if err != nil {
		return fmt.Errorf("add membership: %w", err)
	}
	return nil
}

// ProjectsForUser lists the projects a dashboard session can open, with the
// caller's role and how many domains each has.
func (s *Store) ProjectsForUser(ctx context.Context, userID string) ([]Membership, error) {
	rows, err := s.db.Query(ctx, `
		SELECT p.id, p.slug, p.name, m.role,
		       (SELECT count(*) FROM domains d WHERE d.project_id = p.id), p.created_at, m.created_at
		FROM project_memberships m
		JOIN projects p ON p.id = m.project_id
		WHERE m.user_id = $1
		ORDER BY p.created_at, p.id`, userID)
	if err != nil {
		return nil, fmt.Errorf("projects for user: %w", err)
	}
	defer rows.Close()
	var out []Membership
	for rows.Next() {
		var m Membership
		if err := rows.Scan(&m.ProjectID, &m.ProjectSlug, &m.ProjectName, &m.Role, &m.Domains, &m.ProjectCreatedAt, &m.JoinedAt); err != nil {
			return nil, fmt.Errorf("scan membership: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
