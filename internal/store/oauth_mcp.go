package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
)

// OAuthClient is a dynamically registered public MCP OAuth 2.1 client (RFC 7591).
type OAuthClient struct {
	ID                      string    `json:"client_id"`
	ClientName              string    `json:"client_name"`
	RedirectURIs            []string  `json:"redirect_uris"`
	GrantTypes              []string  `json:"grant_types"`
	TokenEndpointAuthMethod string    `json:"token_endpoint_auth_method"`
	CreatedAt               time.Time `json:"created_at"`
}

// OAuthAuthCode is a single-use PKCE authorization code bound to a user, project, and scopes.
type OAuthAuthCode struct {
	ID                  string
	ClientID            string
	UserID              string
	ProjectID           string
	RedirectURI         string
	Scopes              []string
	CodeChallenge       string
	CodeChallengeMethod string
	ExpiresAt           time.Time
	ConsumedAt          *time.Time
	CreatedAt           time.Time
}

// OAuthToken stores hashed access and refresh tokens issued to an MCP OAuth client.
type OAuthToken struct {
	ID               string
	AuthCodeID       *string
	ClientID         string
	UserID           string
	ProjectID        string
	Scopes           []string
	ExpiresAt        time.Time
	RefreshExpiresAt *time.Time
	LastUsedAt       *time.Time
	RevokedAt        *time.Time
	CreatedAt        time.Time
}

// OAuthGrant is a user-visible active OAuth authorization for the Connect UI.
type OAuthGrant struct {
	ID          string     `json:"id"`
	ClientID    string     `json:"client_id"`
	ClientName  string     `json:"client_name"`
	ProjectID   string     `json:"project_id"`
	ProjectSlug string     `json:"project_slug"`
	ProjectName string     `json:"project_name"`
	Scopes      []string   `json:"scopes"`
	ExpiresAt   time.Time  `json:"expires_at"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

func (s *Store) CreateOAuthClient(ctx context.Context, clientName string, redirectURIs []string) (OAuthClient, error) {
	c := OAuthClient{
		ID:                      id.New("oac"),
		ClientName:              clientName,
		RedirectURIs:            redirectURIs,
		GrantTypes:              []string{"authorization_code", "refresh_token"},
		TokenEndpointAuthMethod: "none",
	}
	err := s.db.QueryRow(ctx, `
		INSERT INTO oauth_clients (id, client_name, redirect_uris, grant_types, token_endpoint_auth_method)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING created_at`,
		c.ID, c.ClientName, c.RedirectURIs, c.GrantTypes, c.TokenEndpointAuthMethod,
	).Scan(&c.CreatedAt)
	if err != nil {
		return OAuthClient{}, err
	}
	return c, nil
}

func (s *Store) GetOAuthClient(ctx context.Context, clientID string) (OAuthClient, error) {
	var c OAuthClient
	err := s.db.QueryRow(ctx, `
		SELECT id, client_name, redirect_uris, grant_types, token_endpoint_auth_method, created_at
		FROM oauth_clients
		WHERE id = $1`, clientID).
		Scan(&c.ID, &c.ClientName, &c.RedirectURIs, &c.GrantTypes, &c.TokenEndpointAuthMethod, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return OAuthClient{}, ErrNotFound
	}
	return c, err
}

func (s *Store) CreateOAuthAuthCode(ctx context.Context, codeHash []byte, clientID, userID, projectID, redirectURI string, scopes []string, codeChallenge, method string, ttl time.Duration) (OAuthAuthCode, error) {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	if method == "" {
		method = "S256"
	}
	ac := OAuthAuthCode{
		ID:                  id.New("oacd"),
		ClientID:            clientID,
		UserID:              userID,
		ProjectID:           projectID,
		RedirectURI:         redirectURI,
		Scopes:              scopes,
		CodeChallenge:       codeChallenge,
		CodeChallengeMethod: method,
		ExpiresAt:           time.Now().UTC().Add(ttl),
	}
	err := s.db.QueryRow(ctx, `
		INSERT INTO oauth_auth_codes (id, code_hash, client_id, user_id, project_id, redirect_uri, scopes, code_challenge, code_challenge_method, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING created_at`,
		ac.ID, codeHash, ac.ClientID, ac.UserID, ac.ProjectID, ac.RedirectURI, ac.Scopes, ac.CodeChallenge, ac.CodeChallengeMethod, ac.ExpiresAt,
	).Scan(&ac.CreatedAt)
	if err != nil {
		return OAuthAuthCode{}, err
	}
	return ac, nil
}

// ConsumeOAuthAuthCode marks a single-use authorization code consumed inside a
// transaction. If the code was already consumed (replay), it revokes every
// token derived from that code per OAuth 2.1 Section 4.1.2 and returns
// replayed=true.
func (s *Store) ConsumeOAuthAuthCode(ctx context.Context, codeHash []byte) (OAuthAuthCode, bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return OAuthAuthCode{}, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var ac OAuthAuthCode
	err = tx.QueryRow(ctx, `
		SELECT id, client_id, user_id, project_id, redirect_uri, scopes, code_challenge, code_challenge_method, expires_at, consumed_at, created_at
		FROM oauth_auth_codes
		WHERE code_hash = $1
		FOR UPDATE`, codeHash).
		Scan(&ac.ID, &ac.ClientID, &ac.UserID, &ac.ProjectID, &ac.RedirectURI, &ac.Scopes, &ac.CodeChallenge, &ac.CodeChallengeMethod, &ac.ExpiresAt, &ac.ConsumedAt, &ac.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return OAuthAuthCode{}, false, ErrNotFound
	}
	if err != nil {
		return OAuthAuthCode{}, false, err
	}
	if ac.ConsumedAt != nil {
		if _, err := tx.Exec(ctx, `UPDATE oauth_tokens SET revoked_at = now() WHERE auth_code_id = $1 AND revoked_at IS NULL`, ac.ID); err != nil {
			return OAuthAuthCode{}, false, err
		}
		if err := tx.Commit(ctx); err != nil {
			return OAuthAuthCode{}, false, err
		}
		return ac, true, nil
	}
	if time.Now().UTC().After(ac.ExpiresAt) {
		return ac, false, ErrNotFound
	}
	if err := tx.QueryRow(ctx, `UPDATE oauth_auth_codes SET consumed_at = now() WHERE id = $1 RETURNING consumed_at`, ac.ID).Scan(&ac.ConsumedAt); err != nil {
		return OAuthAuthCode{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return OAuthAuthCode{}, false, err
	}
	return ac, false, nil
}

func (s *Store) CreateOAuthToken(ctx context.Context, authCodeID *string, clientID, userID, projectID string, scopes []string, accessHash, refreshHash []byte, accessTTL, refreshTTL time.Duration) (OAuthToken, error) {
	now := time.Now().UTC()
	tok := OAuthToken{
		ID:         id.New("oat"),
		AuthCodeID: authCodeID,
		ClientID:   clientID,
		UserID:     userID,
		ProjectID:  projectID,
		Scopes:     scopes,
		ExpiresAt:  now.Add(accessTTL),
	}
	var refExp *time.Time
	if len(refreshHash) > 0 && refreshTTL > 0 {
		t := now.Add(refreshTTL)
		refExp = &t
		tok.RefreshExpiresAt = refExp
	}
	err := s.db.QueryRow(ctx, `
		INSERT INTO oauth_tokens (id, auth_code_id, client_id, user_id, project_id, scopes, access_token_hash, refresh_token_hash, expires_at, refresh_expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING created_at`,
		tok.ID, tok.AuthCodeID, tok.ClientID, tok.UserID, tok.ProjectID, tok.Scopes, accessHash, refreshHash, tok.ExpiresAt, refExp,
	).Scan(&tok.CreatedAt)
	if err != nil {
		return OAuthToken{}, err
	}
	return tok, nil
}

// RotateOAuthRefreshToken atomically revokes the presented refresh token and
// issues a new access+refresh pair tied to the same authorization grant.
func (s *Store) RotateOAuthRefreshToken(ctx context.Context, clientID string, oldRefreshHash, newAccessHash, newRefreshHash []byte, accessTTL, refreshTTL time.Duration) (OAuthToken, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return OAuthToken{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var prev OAuthToken
	err = tx.QueryRow(ctx, `
		SELECT id, auth_code_id, client_id, user_id, project_id, scopes, refresh_expires_at, revoked_at
		FROM oauth_tokens
		WHERE refresh_token_hash = $1
		FOR UPDATE`, oldRefreshHash).
		Scan(&prev.ID, &prev.AuthCodeID, &prev.ClientID, &prev.UserID, &prev.ProjectID, &prev.Scopes, &prev.RefreshExpiresAt, &prev.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return OAuthToken{}, ErrNotFound
	}
	if err != nil {
		return OAuthToken{}, err
	}
	if prev.ClientID != clientID || prev.RevokedAt != nil || (prev.RefreshExpiresAt != nil && time.Now().UTC().After(*prev.RefreshExpiresAt)) {
		return OAuthToken{}, ErrNotFound
	}
	if _, err := tx.Exec(ctx, `UPDATE oauth_tokens SET revoked_at = now() WHERE id = $1`, prev.ID); err != nil {
		return OAuthToken{}, err
	}
	now := time.Now().UTC()
	next := OAuthToken{
		ID:         id.New("oat"),
		AuthCodeID: prev.AuthCodeID,
		ClientID:   prev.ClientID,
		UserID:     prev.UserID,
		ProjectID:  prev.ProjectID,
		Scopes:     prev.Scopes,
		ExpiresAt:  now.Add(accessTTL),
	}
	refExp := now.Add(refreshTTL)
	next.RefreshExpiresAt = &refExp
	err = tx.QueryRow(ctx, `
		INSERT INTO oauth_tokens (id, auth_code_id, client_id, user_id, project_id, scopes, access_token_hash, refresh_token_hash, expires_at, refresh_expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING created_at`,
		next.ID, next.AuthCodeID, next.ClientID, next.UserID, next.ProjectID, next.Scopes, newAccessHash, newRefreshHash, next.ExpiresAt, refExp,
	).Scan(&next.CreatedAt)
	if err != nil {
		return OAuthToken{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return OAuthToken{}, err
	}
	return next, nil
}

// AuthenticateOAuthAccessToken maps a valid, unrevoked, unexpired OAuth access
// token to the same APIKey principal middleware and handlers already consume.
func (s *Store) AuthenticateOAuthAccessToken(ctx context.Context, accessHash []byte) (APIKey, error) {
	var k APIKey
	var tokID, clientName string
	err := s.db.QueryRow(ctx, `
		SELECT t.id, t.project_id, p.slug, c.client_name, t.scopes,
		       p.rate_limit_key_per_minute, p.rate_limit_project_per_minute
		FROM oauth_tokens t
		JOIN projects p ON p.id = t.project_id
		JOIN oauth_clients c ON c.id = t.client_id
		WHERE t.access_token_hash = $1
		  AND t.revoked_at IS NULL
		  AND t.expires_at > now()`, accessHash).
		Scan(&tokID, &k.ProjectID, &k.ProjectSlug, &clientName, &k.Scopes, &k.RateLimitKeyPerMinute, &k.RateLimitProjectPerMinute)
	if errors.Is(err, pgx.ErrNoRows) {
		return APIKey{}, ErrNotFound
	}
	if err != nil {
		return APIKey{}, err
	}
	k.ID = "oauth:" + tokID
	k.Name = "oauth:" + clientName
	k.Mode = "live"
	return k, nil
}

func (s *Store) TouchOAuthToken(ctx context.Context, tokenID string) error {
	_, err := s.db.Exec(ctx, `UPDATE oauth_tokens SET last_used_at = now() WHERE id = $1`, tokenID)
	return err
}

func (s *Store) RevokeOAuthTokenByHash(ctx context.Context, hash []byte) error {
	_, err := s.db.Exec(ctx, `
		UPDATE oauth_tokens
		SET revoked_at = now()
		WHERE (access_token_hash = $1 OR refresh_token_hash = $1)
		  AND revoked_at IS NULL`, hash)
	return err
}

func (s *Store) ListUserOAuthGrants(ctx context.Context, userID string) ([]OAuthGrant, error) {
	rows, err := s.db.Query(ctx, `
		SELECT t.id, t.client_id, c.client_name, t.project_id, p.slug, p.name,
		       t.scopes, t.expires_at, t.last_used_at, t.created_at
		FROM oauth_tokens t
		JOIN oauth_clients c ON c.id = t.client_id
		JOIN projects p ON p.id = t.project_id
		WHERE t.user_id = $1 AND t.revoked_at IS NULL
		ORDER BY t.created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]OAuthGrant, 0)
	for rows.Next() {
		var g OAuthGrant
		if err := rows.Scan(&g.ID, &g.ClientID, &g.ClientName, &g.ProjectID, &g.ProjectSlug, &g.ProjectName, &g.Scopes, &g.ExpiresAt, &g.LastUsedAt, &g.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) RevokeUserOAuthGrant(ctx context.Context, userID, grantID string) error {
	tag, err := s.db.Exec(ctx, `
		UPDATE oauth_tokens
		SET revoked_at = now()
		WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL`, grantID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
