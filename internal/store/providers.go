package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
)

// ErrProviderInUse means a domain still selects the provider.
var ErrProviderInUse = errors.New("provider is in use")

// Provider is one outbound transport configured in a project. Non-secret
// routing fields are columns; CredentialsEncrypted holds every secret as
// one AES-GCM blob (JSON, see ProviderCredentials) and is never returned
// by the API.
type Provider struct {
	ID                   string
	ProjectID            string
	Name                 string
	Type                 string
	Region               *string
	Host                 *string
	Port                 *int
	Security             *string
	HELO                 *string
	CredentialsEncrypted []byte
	// Health mirror written by the outbox worker on each handoff outcome
	// (see RecordProviderFailure/RecordProviderSuccess, provider_health.go):
	// the failover tracker's durable copy, read by GET /v1/providers/health.
	ConsecutiveFailures int
	CooldownUntil       *time.Time
	LastSuccessAt       *time.Time
	LastFailureAt       *time.Time
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// ProviderCredentials is the plaintext inside CredentialsEncrypted. Only
// the fields the provider type needs are populated.
type ProviderCredentials struct {
	AccessKeyID     string `json:"access_key_id,omitempty"`
	SecretAccessKey string `json:"secret_access_key,omitempty"`
	Username        string `json:"username,omitempty"`
	Password        string `json:"password,omitempty"`
	// Postmark fields. ServerToken is the API credential; MessageStream is
	// routing config kept in the sealed blob to avoid a new column;
	// WebhookUsername/WebhookPassword are the optional HTTP Basic Auth
	// pair for the Postmark event webhook (both set or both empty).
	ServerToken     string `json:"server_token,omitempty"`
	MessageStream   string `json:"message_stream,omitempty"`
	WebhookUsername string `json:"webhook_username,omitempty"`
	WebhookPassword string `json:"webhook_password,omitempty"`
	// Mailgun and Brevo fields. APIKey is the API credential (Mailgun
	// HTTP Basic auth user "api"; Brevo's api-key header); Domain is the
	// Mailgun sending domain used in the API path (empty derives it from
	// the sender address); SigningKey is the optional Mailgun webhook
	// signing key (empty leaves the provider row id in the webhook path
	// as the only credential, like Postmark without Basic Auth). Brevo
	// rows reuse the WebhookUsername/WebhookPassword Basic Auth pair
	// above for their event webhook, the Postmark pattern.
	APIKey string `json:"api_key,omitempty"`
	// Scaleway TEM fields. APIKey is the IAM secret key sent as
	// X-Auth-Token; ProjectID is the Scaleway project the send bills to
	// (required); the row Region column carries the TEM region.
	ProjectID  string `json:"project_id,omitempty"`
	SigningKey string `json:"signing_key,omitempty"`
	Domain     string `json:"domain,omitempty"`
	// Cloudflare fields. APIToken is the Bearer credential; AccountID is
	// the Cloudflare account the token is scoped to (kept in the sealed
	// blob to avoid a new column). Cloudflare rows reuse the
	// WebhookUsername/WebhookPassword Basic Auth pair above for their
	// event webhook, the Brevo pattern.
	APIToken  string `json:"api_token,omitempty"`
	AccountID string `json:"account_id,omitempty"`
	// SendGrid field. WebhookPublicKey is the optional ECDSA P-256
	// public key for Event Webhook signature verification (empty
	// leaves the provider row id in the webhook path as the only
	// credential, like Postmark without Basic Auth).
	WebhookPublicKey string `json:"public_key,omitempty"`
	// SMTP SASL fields (smtp rows only). AuthMethod pins the mechanism
	// ("", "auto", "plain", "login", "cram-md5" or "xoauth2"); empty is
	// the historical automatic selection. XOAUTH2 exchanges the OAuth2
	// refresh-token trio below for an access token (internal/oauth2token,
	// over a netguard-guarded client) at connect time; OAuthProvider is
	// "google" (empty) or "microsoft" (OAuthTenantID defaults to
	// "common"), OAuthScope is the optional granted scope (Microsoft
	// SMTP usually needs https://outlook.office365.com/SMTP.Send), and
	// OAuthTokenURL optionally overrides the token endpoint. The trio
	// is required when AuthMethod is "xoauth2" and enables automatic
	// XOAUTH2 under "auto" when the server advertises it. All of it is
	// write-only, sealed with the other credentials.
	AuthMethod        string `json:"auth_method,omitempty"`
	OAuthProvider     string `json:"oauth_provider,omitempty"`
	OAuthTenantID     string `json:"oauth_tenant_id,omitempty"`
	OAuthClientID     string `json:"oauth_client_id,omitempty"`
	OAuthClientSecret string `json:"oauth_client_secret,omitempty"`
	OAuthRefreshToken string `json:"oauth_refresh_token,omitempty"`
	OAuthScope        string `json:"oauth_scope,omitempty"`
	OAuthTokenURL     string `json:"oauth_token_url,omitempty"`
}

func (c ProviderCredentials) Marshal() ([]byte, error) {
	return json.Marshal(c)
}

func UnmarshalProviderCredentials(plaintext []byte) (ProviderCredentials, error) {
	var c ProviderCredentials
	if err := json.Unmarshal(plaintext, &c); err != nil {
		return ProviderCredentials{}, fmt.Errorf("provider credentials: %w", err)
	}
	return c, nil
}

const providerColumns = `id, project_id, name, type, region, host, port, security, helo,
	credentials_encrypted, consecutive_failures, cooldown_until, last_success_at, last_failure_at, created_at, updated_at`

func scanProvider(row pgx.Row) (Provider, error) {
	var p Provider
	err := row.Scan(&p.ID, &p.ProjectID, &p.Name, &p.Type, &p.Region, &p.Host, &p.Port, &p.Security, &p.HELO,
		&p.CredentialsEncrypted, &p.ConsecutiveFailures, &p.CooldownUntil, &p.LastSuccessAt, &p.LastFailureAt,
		&p.CreatedAt, &p.UpdatedAt)
	return p, err
}

func (s *Store) CreateProvider(ctx context.Context, p Provider, actors ...EventActor) (Provider, error) {
	p.ID = id.New("pv")
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Provider{}, fmt.Errorf("begin create provider: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	err = tx.QueryRow(ctx, `
		INSERT INTO providers (id, project_id, name, type, region, host, port, security, helo, credentials_encrypted)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING created_at, updated_at`, p.ID, p.ProjectID, p.Name, p.Type, p.Region, p.Host, p.Port, p.Security, p.HELO, p.CredentialsEncrypted,
	).Scan(&p.CreatedAt, &p.UpdatedAt)
	if isUniqueViolation(err) {
		return Provider{}, ErrExists
	}
	if err != nil {
		return Provider{}, fmt.Errorf("create provider: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, p.ProjectID, "provider.created", "provider", p.ID, map[string]any{
		"name": p.Name, "type": p.Type,
	}, firstActor(actors)); err != nil {
		return Provider{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Provider{}, fmt.Errorf("commit create provider: %w", err)
	}
	return p, nil
}

func (s *Store) ListProviders(ctx context.Context, projectID string) ([]Provider, error) {
	rows, err := s.db.Query(ctx, `SELECT `+providerColumns+` FROM providers WHERE project_id = $1 ORDER BY name`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list providers: %w", err)
	}
	defer rows.Close()
	var out []Provider
	for rows.Next() {
		p, err := scanProvider(rows)
		if err != nil {
			return nil, fmt.Errorf("scan provider: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetProvider(ctx context.Context, projectID, providerID string) (Provider, error) {
	p, err := scanProvider(s.db.QueryRow(ctx, `SELECT `+providerColumns+` FROM providers WHERE project_id = $1 AND id = $2`, projectID, providerID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Provider{}, ErrNotFound
	}
	if err != nil {
		return Provider{}, fmt.Errorf("read provider: %w", err)
	}
	return p, err
}

// ProviderByID reads a provider without a project scope. The Postmark
// event webhook is unauthenticated by API key, so the unguessable row id
// in its path is the lookup key; callers must still check the row's type
// and, for webhook events, that the matched email belongs to the row's
// project.
func (s *Store) ProviderByID(ctx context.Context, providerID string) (Provider, error) {
	p, err := scanProvider(s.db.QueryRow(ctx, `SELECT `+providerColumns+` FROM providers WHERE id = $1`, providerID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Provider{}, ErrNotFound
	}
	if err != nil {
		return Provider{}, fmt.Errorf("read provider by id: %w", err)
	}
	return p, err
}

// UpdateProvider writes the whole row; the handler merges partial input
// onto the current row first, so omitted fields keep their values.
func (s *Store) UpdateProvider(ctx context.Context, projectID string, p Provider, actor EventActor) (Provider, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Provider{}, fmt.Errorf("begin update provider: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	p, err = scanProvider(tx.QueryRow(ctx, `
		UPDATE providers SET name = $3, region = $4, host = $5, port = $6, security = $7, helo = $8,
			credentials_encrypted = $9, updated_at = now()
		WHERE project_id = $1 AND id = $2
		RETURNING `+providerColumns, projectID, p.ID, p.Name, p.Region, p.Host, p.Port, p.Security, p.HELO, p.CredentialsEncrypted))
	if errors.Is(err, pgx.ErrNoRows) {
		return Provider{}, ErrNotFound
	}
	if isUniqueViolation(err) {
		return Provider{}, ErrExists
	}
	if err != nil {
		return Provider{}, fmt.Errorf("update provider: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "provider.updated", "provider", p.ID, map[string]any{
		"name": p.Name, "type": p.Type,
	}, actor); err != nil {
		return Provider{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Provider{}, fmt.Errorf("commit update provider: %w", err)
	}
	return p, nil
}

func (s *Store) DeleteProvider(ctx context.Context, projectID, providerID string, actor EventActor) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete provider: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var inUse int
	err = tx.QueryRow(ctx, `SELECT count(*) FROM domains WHERE project_id = $1 AND (provider_id = $2 OR $2 = ANY(provider_chain))`, projectID, providerID).Scan(&inUse)
	if err != nil {
		return fmt.Errorf("count domains using provider: %w", err)
	}
	if inUse == 0 {
		// A provider serving as its project's default is in use too; the
		// FK RESTRICT backs this check against a concurrent set.
		err = tx.QueryRow(ctx, `SELECT count(*) FROM projects WHERE id = $1 AND default_provider_id = $2`, projectID, providerID).Scan(&inUse)
		if err != nil {
			return fmt.Errorf("count project default using provider: %w", err)
		}
	}
	if inUse > 0 {
		return ErrProviderInUse
	}
	var name, typ string
	err = tx.QueryRow(ctx, `DELETE FROM providers WHERE project_id = $1 AND id = $2 RETURNING name, type`, projectID, providerID).Scan(&name, &typ)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("delete provider: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "provider.deleted", "provider", providerID, map[string]any{
		"name": name, "type": typ,
	}, actor); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit delete provider: %w", err)
	}
	return nil
}
