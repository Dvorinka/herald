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
	TOTPEnabled  bool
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
	// IPAddress and UserAgent are the sign-in provenance recorded at
	// creation; nil for rows that predate provenance or signed in
	// without a parseable peer / agent header.
	IPAddress *string
	UserAgent *string
}

type Membership struct {
	ProjectID        string
	ProjectSlug      string
	ProjectName      string
	Role             string
	Domains          int
	BrandColor       *string
	BrandName        *string
	ProjectCreatedAt time.Time
	JoinedAt         time.Time
	// RateLimitKeyPerMinute / RateLimitProjectPerMinute are the project's
	// stored bucket overrides (nil = no override), loaded from the same
	// projects join so session auth resolves the effective limit with no
	// extra query (mirrors APIKey).
	RateLimitKeyPerMinute     *int
	RateLimitProjectPerMinute *int
	RequireTOTP               bool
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

// CreateOIDCUser creates a dashboard account for a verified OIDC sign-in.
// passwordHash is an unusable random hash minted by the API layer (the
// column is NOT NULL): the account signs in through the issuer, not a
// local password, until an operator-set password replaces it. ErrExists
// means the verified email already has an account; the caller must fail
// closed (unauthenticated email linking is forbidden — see BindOIDCIdentity
// callers) instead of duplicating or silently re-routing the user.
func (s *Store) CreateOIDCUser(ctx context.Context, name, email, passwordHash string) (User, error) {
	u := User{ID: id.New("usr"), Name: strings.TrimSpace(name), Email: strings.ToLower(strings.TrimSpace(email)), PasswordHash: passwordHash}
	err := s.db.QueryRow(ctx, `
		INSERT INTO users (id, name, email, password_hash)
		VALUES ($1, $2, $3, $4)
		RETURNING created_at`, u.ID, u.Name, u.Email, u.PasswordHash,
	).Scan(&u.CreatedAt)
	if isUniqueViolation(err) {
		return User{}, ErrExists
	}
	if err != nil {
		return User{}, fmt.Errorf("create oidc user: %w", err)
	}
	return u, nil
}

// OIDCIdentity is one bound (issuer, subject) pair for a user. The pair —
// never the email — is the durable sign-in identity: an IdP may reassign
// an email address to a different person, but a subject stays with the
// account it was first bound to.
type OIDCIdentity struct {
	ID          string
	UserID      string
	Issuer      string
	Subject     string
	Email       *string
	CreatedAt   time.Time
	LastLoginAt time.Time
}

const oidcIdentityColumns = `id, user_id, issuer, subject, email, created_at, last_login_at`

func scanOIDCIdentity(row pgx.Row) (OIDCIdentity, error) {
	var o OIDCIdentity
	err := row.Scan(&o.ID, &o.UserID, &o.Issuer, &o.Subject, &o.Email, &o.CreatedAt, &o.LastLoginAt)
	return o, err
}

// UserByOIDCIdentity resolves a bound (issuer, subject) pair to its user.
// ErrNotFound means the pair was never bound; the caller may bind it only
// through an explicit authenticated link flow, never by email alone.
func (s *Store) UserByOIDCIdentity(ctx context.Context, issuer, subject string) (User, error) {
	u, err := scanUser(s.db.QueryRow(ctx, `
		SELECT u.id, u.name, u.email, u.password_hash, u.created_at FROM users u
		JOIN user_oidc_identities oi ON oi.user_id = u.id
		WHERE oi.issuer = $1 AND oi.subject = $2`, strings.TrimRight(strings.TrimSpace(issuer), "/"), subject))
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("user by oidc identity: %w", err)
	}
	return u, nil
}

// OIDCIdentityFor returns the binding row for a pair, if any.
func (s *Store) OIDCIdentityFor(ctx context.Context, issuer, subject string) (OIDCIdentity, error) {
	o, err := scanOIDCIdentity(s.db.QueryRow(ctx, `SELECT `+oidcIdentityColumns+` FROM user_oidc_identities WHERE issuer = $1 AND subject = $2`, strings.TrimRight(strings.TrimSpace(issuer), "/"), subject))
	if errors.Is(err, pgx.ErrNoRows) {
		return OIDCIdentity{}, ErrNotFound
	}
	if err != nil {
		return OIDCIdentity{}, fmt.Errorf("oidc identity: %w", err)
	}
	return o, err
}

// BindOIDCIdentity upserts the (issuer, subject) binding for a user,
// refreshing last_login_at (and the last-seen email) on repeat sign-ins.
// A pair already bound to a DIFFERENT user is ErrExists: rebinding never
// silently re-routes a subject to another account.
func (s *Store) BindOIDCIdentity(ctx context.Context, userID, issuer, subject, email string) (OIDCIdentity, error) {
	issuer = strings.TrimRight(strings.TrimSpace(issuer), "/")
	var emailArg any
	if e := strings.ToLower(strings.TrimSpace(email)); e != "" {
		emailArg = e
	}
	o, err := scanOIDCIdentity(s.db.QueryRow(ctx, `
		INSERT INTO user_oidc_identities (id, user_id, issuer, subject, email)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (issuer, subject) DO UPDATE
			SET last_login_at = now(),
			    email = COALESCE(EXCLUDED.email, user_oidc_identities.email)
			WHERE user_oidc_identities.user_id = EXCLUDED.user_id
		RETURNING `+oidcIdentityColumns, id.New("oid"), userID, issuer, subject, emailArg))
	if errors.Is(err, pgx.ErrNoRows) {
		return OIDCIdentity{}, ErrExists
	}
	if isUniqueViolation(err) {
		return OIDCIdentity{}, ErrExists
	}
	if err != nil {
		return OIDCIdentity{}, fmt.Errorf("bind oidc identity: %w", err)
	}
	return o, nil
}

// SyncMembershipRole updates a user's role in one project (the opt-in
// OIDC group-to-role sync writes through here). Update-only: it never
// re-inserts a membership, so a concurrently revoked membership is not
// resurrected (ErrNotFound). ErrLastOwner when the sync would demote the
// project's sole owner.
func (s *Store) SyncMembershipRole(ctx context.Context, projectID, userID, role string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin sync membership role: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockMembers(ctx, tx, projectID); err != nil {
		return err
	}
	var current string
	err = tx.QueryRow(ctx, `SELECT role FROM project_memberships WHERE project_id = $1 AND user_id = $2`, projectID, userID).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("read member role: %w", err)
	}
	if current == role {
		return nil
	}
	if current == "owner" && role != "owner" {
		owners, err := countOwnersTx(ctx, tx, projectID)
		if err != nil {
			return err
		}
		if owners <= 1 {
			return ErrLastOwner
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE project_memberships SET role = $3 WHERE project_id = $1 AND user_id = $2`, projectID, userID, role); err != nil {
		return fmt.Errorf("sync membership role: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit sync membership role: %w", err)
	}
	return nil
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
func (s *Store) CreateSession(ctx context.Context, userID string, tokenHash, csrfHash []byte, expiresAt time.Time, ipAddress, userAgent string) (Session, error) {
	sess := Session{ID: id.New("ses"), UserID: userID, TokenHash: tokenHash, CSRFHash: csrfHash, ExpiresAt: expiresAt}
	if ipAddress != "" {
		sess.IPAddress = &ipAddress
	}
	if userAgent != "" {
		sess.UserAgent = &userAgent
	}
	err := s.db.QueryRow(ctx, `
		INSERT INTO sessions (id, user_id, token_hash, csrf_hash, expires_at, ip_address, user_agent)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING created_at`, sess.ID, sess.UserID, sess.TokenHash, sess.CSRFHash, sess.ExpiresAt, sess.IPAddress, sess.UserAgent,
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
	var dbNow time.Time
	err := s.db.QueryRow(ctx, `
		SELECT s.id, s.user_id, s.token_hash, s.csrf_hash, s.created_at, s.expires_at, s.last_seen_at, s.revoked_at,
		       u.id, u.name, u.email, u.password_hash, u.created_at, (u.totp_enabled_at IS NOT NULL), now()
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.revoked_at IS NULL AND s.expires_at > now()`, tokenHash,
	).Scan(&sess.ID, &sess.UserID, &sess.TokenHash, &sess.CSRFHash, &sess.CreatedAt, &sess.ExpiresAt, &sess.LastSeenAt, &sess.RevokedAt,
		&u.ID, &u.Name, &u.Email, &u.PasswordHash, &u.CreatedAt, &u.TOTPEnabled, &dbNow)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, User{}, ErrNotFound
	}
	if err != nil {
		return Session{}, User{}, fmt.Errorf("session by token: %w", err)
	}
	// Minute precision is plenty: judge staleness against Postgres time and
	// guard the UPDATE with the same predicate so concurrent tabs never stampede.
	// Marking is best-effort so transient lock contention cannot 503 a valid session.
	if sess.LastSeenAt == nil || dbNow.Sub(*sess.LastSeenAt) >= time.Minute {
		tag, err := s.db.Exec(ctx, `
			UPDATE sessions SET last_seen_at = now()
			WHERE id = $1 AND (last_seen_at IS NULL OR last_seen_at < now() - interval '1 minute')`, sess.ID)
		if err == nil && tag.RowsAffected() == 1 {
			sess.LastSeenAt = &dbNow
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

// ListSessionsForUser returns the user's live sessions, newest first.
// Expired and revoked rows stay as audit history but are not listed.
func (s *Store) ListSessionsForUser(ctx context.Context, userID string) ([]Session, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id, user_id, token_hash, csrf_hash, created_at, expires_at, last_seen_at, revoked_at, ip_address, user_agent
		FROM sessions
		WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > now()
		ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	defer rows.Close()
	sessions := []Session{}
	for rows.Next() {
		var sess Session
		if err := rows.Scan(&sess.ID, &sess.UserID, &sess.TokenHash, &sess.CSRFHash, &sess.CreatedAt, &sess.ExpiresAt, &sess.LastSeenAt, &sess.RevokedAt, &sess.IPAddress, &sess.UserAgent); err != nil {
			return nil, fmt.Errorf("scan session: %w", err)
		}
		sessions = append(sessions, sess)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	return sessions, nil
}

// RevokeSessionForUser revokes one session owned by the user; a session that
// is unknown, already revoked, or another user's is ErrNotFound.
func (s *Store) RevokeSessionForUser(ctx context.Context, userID, sessionID string) error {
	tag, err := s.db.Exec(ctx, `UPDATE sessions SET revoked_at = now() WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL`, sessionID, userID)
	if err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// RevokeOtherSessions revokes every live session of the user except the
// given one and reports how many that was.
func (s *Store) RevokeOtherSessions(ctx context.Context, userID, exceptID string) (int, error) {
	tag, err := s.db.Exec(ctx, `UPDATE sessions SET revoked_at = now() WHERE user_id = $1 AND id <> $2 AND revoked_at IS NULL AND expires_at > now()`, userID, exceptID)
	if err != nil {
		return 0, fmt.Errorf("revoke other sessions: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// SetUserPassword replaces the user's password hash and revokes every live
// session except the given one, so other devices must sign in again.
func (s *Store) SetUserPassword(ctx context.Context, userID, passwordHash, exceptSessionID string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, userID, passwordHash); err != nil {
		return fmt.Errorf("set password: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE sessions SET revoked_at = now() WHERE user_id = $1 AND id <> $2 AND revoked_at IS NULL`, userID, exceptSessionID); err != nil {
		return fmt.Errorf("revoke other sessions: %w", err)
	}
	return tx.Commit(ctx)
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

// TotpState is one user's authenticator-app enrollment. SecretEnc is set
// only once TOTP is enabled; PendingEnc holds the secret between enrollment
// start and confirmation. Both are sealed with HERALD_SECRET_KEY.
type TotpState struct {
	Enabled    bool
	SecretEnc  []byte
	PendingEnc []byte
	LastStep   int64
}

func (s *Store) TotpForUser(ctx context.Context, userID string) (TotpState, error) {
	var st TotpState
	var enabledAt *time.Time
	err := s.db.QueryRow(ctx, `
		SELECT totp_secret_enc, totp_pending_enc, totp_enabled_at, totp_last_step
		FROM users WHERE id = $1`, userID).Scan(&st.SecretEnc, &st.PendingEnc, &enabledAt, &st.LastStep)
	if errors.Is(err, pgx.ErrNoRows) {
		return TotpState{}, ErrNotFound
	}
	if err != nil {
		return TotpState{}, fmt.Errorf("totp for user: %w", err)
	}
	st.Enabled = enabledAt != nil
	return st, nil
}

// SetTotpPending stores a freshly generated enrollment secret. ErrExists
// means TOTP is already enabled, so the pending secret must not replace it.
func (s *Store) SetTotpPending(ctx context.Context, userID string, pendingEnc []byte) error {
	tag, err := s.db.Exec(ctx, `
		UPDATE users SET totp_pending_enc = $2
		WHERE id = $1 AND totp_enabled_at IS NULL`, userID, pendingEnc)
	if err != nil {
		return fmt.Errorf("set totp pending: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrExists
	}
	return nil
}

// EnableTotp promotes the pending secret, stamps the enable time, and
// installs the recovery-code hashes in one transaction. ErrNotFound means
// there is no pending enrollment to confirm.
func (s *Store) EnableTotp(ctx context.Context, userID string, lastStep int64, recoveryHashes [][]byte) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin enable totp: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `
		UPDATE users
		SET totp_secret_enc = totp_pending_enc, totp_pending_enc = NULL,
		    totp_enabled_at = now(), totp_last_step = $2
		WHERE id = $1 AND totp_enabled_at IS NULL AND totp_pending_enc IS NOT NULL`, userID, lastStep)
	if err != nil {
		return fmt.Errorf("enable totp: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if err := replaceRecoveryCodes(ctx, tx, userID, recoveryHashes); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit enable totp: %w", err)
	}
	return nil
}

// ConsumeTotpStep records a matched time step so the same code cannot be
// replayed inside its validity window. False means the step was already used.
func (s *Store) ConsumeTotpStep(ctx context.Context, userID string, step int64) (bool, error) {
	tag, err := s.db.Exec(ctx, `
		UPDATE users SET totp_last_step = $2
		WHERE id = $1 AND totp_last_step < $2`, userID, step)
	if err != nil {
		return false, fmt.Errorf("consume totp step: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// UseRecoveryCode marks one recovery-code hash used. False means the code
// is unknown or was already spent.
func (s *Store) UseRecoveryCode(ctx context.Context, userID string, codeHash []byte) (bool, error) {
	tag, err := s.db.Exec(ctx, `
		UPDATE user_recovery_codes SET used_at = now()
		WHERE user_id = $1 AND code_hash = $2 AND used_at IS NULL`, userID, codeHash)
	if err != nil {
		return false, fmt.Errorf("use recovery code: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// ReplaceRecoveryCodes swaps in a fresh set of recovery-code hashes.
func (s *Store) ReplaceRecoveryCodes(ctx context.Context, userID string, recoveryHashes [][]byte) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin replace recovery codes: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := replaceRecoveryCodes(ctx, tx, userID, recoveryHashes); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit replace recovery codes: %w", err)
	}
	return nil
}

func replaceRecoveryCodes(ctx context.Context, tx pgx.Tx, userID string, hashes [][]byte) error {
	if _, err := tx.Exec(ctx, `DELETE FROM user_recovery_codes WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("clear recovery codes: %w", err)
	}
	for _, h := range hashes {
		if _, err := tx.Exec(ctx, `
			INSERT INTO user_recovery_codes (user_id, code_hash) VALUES ($1, $2)`, userID, h); err != nil {
			return fmt.Errorf("insert recovery code: %w", err)
		}
	}
	return nil
}

// DisableTotp clears the TOTP secret, any pending enrollment, and every
// recovery code. The account keeps its password and sessions.
func (s *Store) DisableTotp(ctx context.Context, userID string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin disable totp: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
		UPDATE users
		SET totp_secret_enc = NULL, totp_pending_enc = NULL, totp_enabled_at = NULL, totp_last_step = 0
		WHERE id = $1`, userID); err != nil {
		return fmt.Errorf("disable totp: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM user_recovery_codes WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("clear recovery codes: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit disable totp: %w", err)
	}
	return nil
}

// ProjectsForUser lists the projects a dashboard session can open, with the
// caller's role and how many domains each has.
func (s *Store) ProjectsForUser(ctx context.Context, userID string) ([]Membership, error) {
	return projectsForUser(ctx, s.db, userID)
}

func projectsForUser(ctx context.Context, q queryer, userID string) ([]Membership, error) {
	rows, err := q.Query(ctx, `
		SELECT p.id, p.slug, p.name, m.role,
		       (SELECT count(*) FROM domains d WHERE d.project_id = p.id), p.brand_color, p.brand_name, p.created_at, m.created_at,
		       p.rate_limit_key_per_minute, p.rate_limit_project_per_minute, p.require_totp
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
		if err := rows.Scan(&m.ProjectID, &m.ProjectSlug, &m.ProjectName, &m.Role, &m.Domains, &m.BrandColor, &m.BrandName, &m.ProjectCreatedAt, &m.JoinedAt, &m.RateLimitKeyPerMinute, &m.RateLimitProjectPerMinute, &m.RequireTOTP); err != nil {
			return nil, fmt.Errorf("scan membership: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
