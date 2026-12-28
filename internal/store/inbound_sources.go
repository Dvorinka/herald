package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/id"
)

// InboundSourceType values are the transports mail can enter through; see
// docs/transports.md.
const (
	InboundSourcePush     = "push"
	InboundSourceSMTP     = "smtp"
	InboundSourceProvider = "provider"
	InboundSourceIMAP     = "imap"
	InboundSourceSES      = "ses"
	InboundSourceSendGrid = "sendgrid"
	InboundSourceMailgun  = "mailgun"
	InboundSourcePostmark = "postmark"
	InboundSourceJMAP     = "jmap"
	InboundSourceGraph    = "graph"
	InboundSourceGmail    = "gmail"
	InboundSourceWebhook  = "webhook"
)

// InboundSource is one configured way mail enters a project. Non-secret
// routing fields are columns; CredentialsEncrypted holds every secret as
// one AES-GCM blob (see InboundSourceCredentials) and is never returned by
// the API. A push source authenticates with TokenHash instead of
// credentials: only the token's SHA-256 and a display prefix are stored.
// A ses source uses both: its token names its SNS endpoint (like push)
// and its credentials hold the AWS keys that read the receipt bucket.
// A sendgrid source's token names its Inbound Parse endpoint (like
// push/ses); its credentials may hold the optional ECDSA public key
// that verifies the Inbound Parse signature.
// A mailgun source's token names its Routes endpoint and its credentials
// hold the Mailgun signing key; a postmark source's token names its
// inbound webhook endpoint and its credentials optionally hold the
// HTTP Basic Auth pair Postmark is configured with.
type InboundSource struct {
	ID                   string
	ProjectID            string
	DomainID             *string
	Name                 string
	Type                 string
	Enabled              bool
	Host                 *string
	Port                 *int
	Username             *string
	CredentialsEncrypted []byte
	TokenHash            []byte
	TokenPrefix          *string
	Cursor               string
	LastUsedAt           *time.Time
	CreatedAt            time.Time
	UpdatedAt            time.Time
	// IMAP lease (single-owner polling across replicas, Council 2 #3).
	LeaseOwner  *string
	LeaseUntil  *time.Time
	LeaseGen    int64
	CredVersion int64
}

// InboundSourceCredentials is the plaintext inside CredentialsEncrypted.
// Only the fields the source type needs are populated.
type InboundSourceCredentials struct {
	Password string `json:"password,omitempty"`
	// OAuth2 XOAUTH2 sign-in (imap sources only). When OAuthRefreshToken
	// is set the poller exchanges it for an access token and signs in
	// with AUTHENTICATE XOAUTH2 instead of LOGIN; OAuthProvider picks
	// the token endpoint ("google" or "microsoft", empty = infer from
	// the source host). A rotated refresh token replaces this value.
	OAuthClientID     string `json:"oauth_client_id,omitempty"`
	OAuthClientSecret string `json:"oauth_client_secret,omitempty"`
	OAuthRefreshToken string `json:"oauth_refresh_token,omitempty"`
	OAuthProvider     string `json:"oauth_provider,omitempty"`
	// IMAP folder policy (imap sources only; not secrets, stored in
	// the sealed blob like Region): Folder is the mailbox to select
	// (empty = INBOX); after a message commits, DeleteAfter deletes
	// it, else MoveToFolder moves it, else it is flagged \Seen.
	Folder        string `json:"folder,omitempty"`
	MoveToFolder  string `json:"move_to_folder,omitempty"`
	DeleteAfter   bool   `json:"delete_after,omitempty"`
	APIKey        string `json:"api_key,omitempty"`
	SigningSecret string `json:"signing_secret,omitempty"`
	// SES receipt-bucket access (ses sources only). Region is not secret
	// but rides in the same sealed blob so one write replaces all of it.
	// TopicARN pins the SNS TopicArn; BucketName allowlists the S3 bucket.
	AccessKeyID     string `json:"access_key_id,omitempty"`
	SecretAccessKey string `json:"secret_access_key,omitempty"`
	Region          string `json:"region,omitempty"`
	TopicARN        string `json:"topic_arn,omitempty"`
	BucketName      string `json:"bucket_name,omitempty"`
	// SendGrid Inbound Parse verification key (sendgrid sources only).
	// WebhookPublicKey is the optional ECDSA P-256 public key; when set,
	// the Inbound Parse signature must verify against it, and when empty
	// the unguessable per-source token in the path is the only credential
	// (the same optional-auth stance as the SendGrid event webhook).
	WebhookPublicKey string `json:"public_key,omitempty"`
	// Mailgun Routes webhook signing (mailgun sources only): the hex
	// HMAC-SHA256 of timestamp+token is checked against this key.
	SigningKey string `json:"signing_key,omitempty"`
	// JMAP pull sources only. AccessToken is a static bearer token for
	// the JMAP server; empty with Username (row) + Password is HTTP
	// Basic auth instead. MailboxID optionally scopes sync to one
	// mailbox (empty = account-wide Email/changes); AccountID instead
	// overrides the session's primary mail account id.
	AccessToken string `json:"access_token,omitempty"`
	MailboxID   string `json:"mailbox_id,omitempty"`
	AccountID   string `json:"account_id,omitempty"`
	// Generic'][ webhook mapper config (webhook sources only): the
	// JSON mapping object validated by the API layer. Stored sealed
	// with the other credentials.
	MapperJSON string `json:"mapper_json,omitempty"`
	// Postmark inbound webhook Basic Auth (postmark sources only):
	// both set or both empty, mirroring a Postmark provider row's
	// event-webhook pair.
	WebhookUsername string `json:"webhook_username,omitempty"`
	WebhookPassword string `json:"webhook_password,omitempty"`
}

func (c InboundSourceCredentials) Marshal() ([]byte, error) {
	return json.Marshal(c)
}

func UnmarshalInboundSourceCredentials(plaintext []byte) (InboundSourceCredentials, error) {
	var c InboundSourceCredentials
	if err := json.Unmarshal(plaintext, &c); err != nil {
		return InboundSourceCredentials{}, fmt.Errorf("inbound source credentials: %w", err)
	}
	return c, nil
}

func (c InboundSourceCredentials) empty() bool {
	return c.Password == "" && c.OAuthClientID == "" && c.OAuthClientSecret == "" &&
		c.OAuthRefreshToken == "" && c.OAuthProvider == "" &&
		c.Folder == "" && c.MoveToFolder == "" && !c.DeleteAfter &&
		c.APIKey == "" && c.SigningSecret == "" &&
		c.AccessKeyID == "" && c.SecretAccessKey == "" && c.Region == "" && c.TopicARN == "" && c.BucketName == "" &&
		c.SigningKey == "" && c.WebhookUsername == "" && c.WebhookPassword == "" && c.WebhookPublicKey == "" &&
		c.AccessToken == "" && c.MailboxID == "" && c.AccountID == "" && c.MapperJSON == ""
}

const inboundSourceColumns = `id, project_id, domain_id, name, type, enabled, host, port, username,
	credentials_encrypted, token_hash, token_prefix, cursor, last_used_at, created_at, updated_at,
	lease_owner, lease_until, lease_gen, cred_version`

func scanInboundSource(row pgx.Row) (InboundSource, error) {
	var s InboundSource
	err := row.Scan(&s.ID, &s.ProjectID, &s.DomainID, &s.Name, &s.Type, &s.Enabled, &s.Host, &s.Port, &s.Username,
		&s.CredentialsEncrypted, &s.TokenHash, &s.TokenPrefix, &s.Cursor, &s.LastUsedAt, &s.CreatedAt, &s.UpdatedAt,
		&s.LeaseOwner, &s.LeaseUntil, &s.LeaseGen, &s.CredVersion)
	return s, err
}

func (s *Store) CreateInboundSource(ctx context.Context, src InboundSource, actor EventActor) (InboundSource, error) {
	src.ID = id.New("src")
	if src.CredentialsEncrypted == nil {
		src.CredentialsEncrypted = []byte{}
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return InboundSource{}, fmt.Errorf("begin create inbound source: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	err = tx.QueryRow(ctx, `
		INSERT INTO inbound_sources (id, project_id, domain_id, name, type, enabled, host, port, username,
			credentials_encrypted, token_hash, token_prefix)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING created_at, updated_at`, src.ID, src.ProjectID, src.DomainID, src.Name, src.Type, src.Enabled,
		src.Host, src.Port, src.Username, src.CredentialsEncrypted, src.TokenHash, src.TokenPrefix,
	).Scan(&src.CreatedAt, &src.UpdatedAt)
	if isUniqueViolation(err) {
		return InboundSource{}, ErrExists
	}
	if err != nil {
		return InboundSource{}, fmt.Errorf("create inbound source: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, src.ProjectID, "inbound_source.created", "inbound_source", src.ID, map[string]any{
		"name": src.Name, "type": src.Type,
	}, actor); err != nil {
		return InboundSource{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return InboundSource{}, fmt.Errorf("commit create inbound source: %w", err)
	}
	return src, nil
}

func (s *Store) ListInboundSources(ctx context.Context, projectID string) ([]InboundSource, error) {
	rows, err := s.db.Query(ctx, `SELECT `+inboundSourceColumns+` FROM inbound_sources WHERE project_id = $1 ORDER BY name`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list inbound sources: %w", err)
	}
	defer rows.Close()
	var out []InboundSource
	for rows.Next() {
		src, err := scanInboundSource(rows)
		if err != nil {
			return nil, fmt.Errorf("scan inbound source: %w", err)
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

func (s *Store) GetInboundSource(ctx context.Context, projectID, sourceID string) (InboundSource, error) {
	src, err := scanInboundSource(s.db.QueryRow(ctx, `SELECT `+inboundSourceColumns+` FROM inbound_sources WHERE project_id = $1 AND id = $2`, projectID, sourceID))
	if errors.Is(err, pgx.ErrNoRows) {
		return InboundSource{}, ErrNotFound
	}
	if err != nil {
		return InboundSource{}, fmt.Errorf("read inbound source: %w", err)
	}
	return src, err
}

// GetInboundSourceByTokenHash resolves a push source by its token hash.
func (s *Store) GetInboundSourceByTokenHash(ctx context.Context, tokenHash []byte) (InboundSource, error) {
	return s.GetInboundSourceByTokenHashAndType(ctx, tokenHash, InboundSourcePush)
}

// GetInboundSourceByTokenHashAndType resolves an enabled source of one
// token-bearing type (push, ses, sendgrid) by its token hash. Disabled sources and
// other types answer ErrNotFound, so a token can never tell them apart
// from an unknown token.
func (s *Store) GetInboundSourceByTokenHashAndType(ctx context.Context, tokenHash []byte, typ string) (InboundSource, error) {
	src, err := scanInboundSource(s.db.QueryRow(ctx, `SELECT `+inboundSourceColumns+`
		FROM inbound_sources WHERE token_hash = $1 AND type = $2 AND enabled`, tokenHash, typ))
	if errors.Is(err, pgx.ErrNoRows) {
		return InboundSource{}, ErrNotFound
	}
	if err != nil {
		return InboundSource{}, fmt.Errorf("read inbound source by token: %w", err)
	}
	return src, err
}

// UpdateInboundSourceOptions selects how UpdateInboundSourceWithOptions
// treats the sealed credential blob.
type UpdateInboundSourceOptions struct {
	// UpdateCredentials, when false, leaves credentials_encrypted and
	// cred_version untouched: a name-only PATCH can then never clobber
	// a refresh token another replica rotated concurrently, nor bump
	// the version other writers fence on.
	UpdateCredentials bool
	// ExpectedCredVersion is the cred_version the caller read the row
	// at. Required (enforced in the UPDATE's WHERE) when
	// UpdateCredentials is set: a mismatch means the credentials moved
	// under the caller and the update returns ErrCredConflict.
	ExpectedCredVersion int64
}

// UpdateInboundSource writes the whole row including credentials,
// fenced on src.CredVersion; the handler merges partial input onto the
// current row first, so omitted fields keep their values. Credential
// edits use UpdateInboundSourceWithOptions so a credentials-free PATCH
// never writes the blob.
func (s *Store) UpdateInboundSource(ctx context.Context, projectID string, src InboundSource, actor EventActor) (InboundSource, error) {
	return s.UpdateInboundSourceWithOptions(ctx, projectID, src, actor, UpdateInboundSourceOptions{
		UpdateCredentials:   true,
		ExpectedCredVersion: src.CredVersion,
	})
}

// UpdateInboundSourceWithOptions is UpdateInboundSource with explicit
// credential handling. With UpdateCredentials set, the write requires
// cred_version = ExpectedCredVersion: zero rows then means either the
// row is gone (ErrNotFound) or credentials moved (ErrCredConflict).
func (s *Store) UpdateInboundSourceWithOptions(ctx context.Context, projectID string, src InboundSource, actor EventActor, opts UpdateInboundSourceOptions) (InboundSource, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return InboundSource{}, fmt.Errorf("begin update inbound source: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	sourceID := src.ID // scanInboundSource zeroes src on ErrNoRows.
	if opts.UpdateCredentials {
		src, err = scanInboundSource(tx.QueryRow(ctx, `
			UPDATE inbound_sources SET domain_id = $3, name = $4, enabled = $5, host = $6, port = $7, username = $8,
				credentials_encrypted = $9, cred_version = cred_version + 1, updated_at = now()
			WHERE project_id = $1 AND id = $2 AND cred_version = $10
			RETURNING `+inboundSourceColumns, projectID, src.ID, src.DomainID, src.Name, src.Enabled,
			src.Host, src.Port, src.Username, src.CredentialsEncrypted, opts.ExpectedCredVersion))
	} else {
		src, err = scanInboundSource(tx.QueryRow(ctx, `
			UPDATE inbound_sources SET domain_id = $3, name = $4, enabled = $5, host = $6, port = $7, username = $8,
				updated_at = now()
			WHERE project_id = $1 AND id = $2
			RETURNING `+inboundSourceColumns, projectID, src.ID, src.DomainID, src.Name, src.Enabled,
			src.Host, src.Port, src.Username))
	}
	if errors.Is(err, pgx.ErrNoRows) {
		if opts.UpdateCredentials {
			var exists bool
			if existsErr := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM inbound_sources WHERE project_id = $1 AND id = $2)`, projectID, sourceID).Scan(&exists); existsErr != nil {
				return InboundSource{}, fmt.Errorf("check inbound source exists after conflict: %w", existsErr)
			}
			if !exists {
				return InboundSource{}, ErrNotFound
			}
			return InboundSource{}, ErrCredConflict
		}
		return InboundSource{}, ErrNotFound
	}
	if isUniqueViolation(err) {
		return InboundSource{}, ErrExists
	}
	if err != nil {
		return InboundSource{}, fmt.Errorf("update inbound source: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "inbound_source.updated", "inbound_source", src.ID, map[string]any{
		"name": src.Name, "type": src.Type, "enabled": src.Enabled,
	}, actor); err != nil {
		return InboundSource{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return InboundSource{}, fmt.Errorf("commit update inbound source: %w", err)
	}
	return src, nil
}

// PatchInboundSource applies a caller-supplied mutation to one inbound
// source under a row lock: the current row is read FOR UPDATE inside a
// transaction, mutate computes the replacement metadata (and, when it
// reports updateCredentials, the sealed credential blob) from that
// fresh locked row, and the UPDATE lands in the same transaction.
// Concurrent PATCHes therefore serialise on the row lock instead of
// racing a read-merge-write outside any lock: a host-only PATCH can
// never revert a concurrent credential rotation, and a
// credential-only PATCH merges onto the blob that is current at
// update time. When updateCredentials is false the UPDATE leaves
// credentials_encrypted and cred_version untouched, preserving the
// name-only PATCH invariant of UpdateInboundSourceWithOptions (which
// stays for the optimistic-concurrency callers/tests that use it).
func (s *Store) PatchInboundSource(ctx context.Context, projectID, sourceID string, actor EventActor, mutate func(cur InboundSource) (InboundSource, bool, error)) (InboundSource, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return InboundSource{}, fmt.Errorf("begin patch inbound source: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	cur, err := scanInboundSource(tx.QueryRow(ctx, `SELECT `+inboundSourceColumns+` FROM inbound_sources WHERE project_id = $1 AND id = $2 FOR UPDATE`, projectID, sourceID))
	if errors.Is(err, pgx.ErrNoRows) {
		return InboundSource{}, ErrNotFound
	}
	if err != nil {
		return InboundSource{}, fmt.Errorf("read inbound source for patch: %w", err)
	}
	updated, updateCreds, err := mutate(cur)
	if err != nil {
		return InboundSource{}, err
	}
	// Identity and type are not patchable: pin them to the locked row
	// so a mutate that built its result from cur (the expected shape)
	// can never retarget the write at another row or change its type.
	updated.ID = cur.ID
	updated.ProjectID = cur.ProjectID
	updated.Type = cur.Type
	var row InboundSource
	if updateCreds {
		row, err = scanInboundSource(tx.QueryRow(ctx, `
			UPDATE inbound_sources SET domain_id = $3, name = $4, enabled = $5, host = $6, port = $7, username = $8,
				credentials_encrypted = $9, cred_version = cred_version + 1, updated_at = now()
			WHERE project_id = $1 AND id = $2
			RETURNING `+inboundSourceColumns, projectID, sourceID, updated.DomainID, updated.Name, updated.Enabled,
			updated.Host, updated.Port, updated.Username, updated.CredentialsEncrypted))
	} else {
		row, err = scanInboundSource(tx.QueryRow(ctx, `
			UPDATE inbound_sources SET domain_id = $3, name = $4, enabled = $5, host = $6, port = $7, username = $8,
				updated_at = now()
			WHERE project_id = $1 AND id = $2
			RETURNING `+inboundSourceColumns, projectID, sourceID, updated.DomainID, updated.Name, updated.Enabled,
			updated.Host, updated.Port, updated.Username))
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return InboundSource{}, ErrNotFound
	}
	if isUniqueViolation(err) {
		return InboundSource{}, ErrExists
	}
	if err != nil {
		return InboundSource{}, fmt.Errorf("patch inbound source: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "inbound_source.updated", "inbound_source", row.ID, map[string]any{
		"name": row.Name, "type": row.Type, "enabled": row.Enabled,
	}, actor); err != nil {
		return InboundSource{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return InboundSource{}, fmt.Errorf("commit patch inbound source: %w", err)
	}
	return row, nil
}

func (s *Store) DeleteInboundSource(ctx context.Context, projectID, sourceID string, actor EventActor) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete inbound source: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var name, typ string
	err = tx.QueryRow(ctx, `DELETE FROM inbound_sources WHERE project_id = $1 AND id = $2 RETURNING name, type`, projectID, sourceID).Scan(&name, &typ)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("delete inbound source: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "inbound_source.deleted", "inbound_source", sourceID, map[string]any{
		"name": name, "type": typ,
	}, actor); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit delete inbound source: %w", err)
	}
	return nil
}

// RotateInboundSourceToken replaces a push source's token hash and
// records inbound_source.token_rotated in the same transaction. The
// caller has already checked the source is a push source in this
// project. Neither the old nor the new token appears in the event.
func (s *Store) RotateInboundSourceToken(ctx context.Context, projectID, sourceID string, tokenHash []byte, tokenPrefix string, actor EventActor) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin rotate inbound source token: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var name, typ string
	err = tx.QueryRow(ctx, `
		UPDATE inbound_sources SET token_hash = $3, token_prefix = $4, updated_at = now()
		WHERE project_id = $1 AND id = $2 RETURNING name, type`, projectID, sourceID, tokenHash, tokenPrefix).Scan(&name, &typ)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("rotate inbound source token: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "inbound_source.token_rotated", "inbound_source", sourceID, map[string]any{
		"name": name, "type": typ,
	}, actor); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit rotate inbound source token: %w", err)
	}
	return nil
}

// ListEnabledInboundSourcesByType returns every enabled source of one type
// across projects, for a transport that polls on its own schedule (imap).
func (s *Store) ListEnabledInboundSourcesByType(ctx context.Context, typ string) ([]InboundSource, error) {
	rows, err := s.db.Query(ctx, `SELECT `+inboundSourceColumns+` FROM inbound_sources WHERE type = $1 AND enabled ORDER BY project_id, name`, typ)
	if err != nil {
		return nil, fmt.Errorf("list enabled inbound sources: %w", err)
	}
	defer rows.Close()
	var out []InboundSource
	for rows.Next() {
		src, err := scanInboundSource(rows)
		if err != nil {
			return nil, fmt.Errorf("scan inbound source: %w", err)
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

// UpdateInboundSourceCursor records a transport's resume position (for
// imap, "UIDVALIDITY:lastUID"). It is informational: the poller's unseen
// search stays authoritative, so a stale cursor can never skip mail.
func (s *Store) UpdateInboundSourceCursor(ctx context.Context, sourceID, cursor string) error {
	_, err := s.db.Exec(ctx, `UPDATE inbound_sources SET cursor = $2 WHERE id = $1`, sourceID, cursor)
	if err != nil {
		return fmt.Errorf("update inbound source cursor: %w", err)
	}
	return nil
}

// UpdateInboundSourceCredentials replaces one source's sealed credential
// blob, for a transport that rotates its own secrets in place (the imap
// poller persisting a rotated OAuth2 refresh token). Keyed by source id
// alone: the worker owns the refresh, the project scope was checked when
// the source was configured.
func (s *Store) UpdateInboundSourceCredentials(ctx context.Context, sourceID string, sealed []byte) error {
	tag, err := s.db.Exec(ctx, `UPDATE inbound_sources SET credentials_encrypted = $2, cred_version = cred_version + 1, updated_at = now() WHERE id = $1`, sourceID, sealed)
	if err != nil {
		return fmt.Errorf("update inbound source credentials: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Pool exposes the underlying pool for the `herald secrets rotate`
// maintenance command (cmd/herald/secrets.go), which must scan sealed
// columns across tables. Application code should use typed Store
// methods instead.
func (s *Store) Pool() *pgxpool.Pool { return s.db }

// AcquireIMAPLease takes (or re-takes, for the same owner) the
// single-owner lease on an IMAP source. It succeeds when the lease is
// free, expired, or already held by owner; each acquisition bumps
// lease_gen, fencing any previous holder. Returns the new generation.
func (s *Store) AcquireIMAPLease(ctx context.Context, sourceID, owner string, ttl time.Duration) (leaseGen int64, acquired bool, err error) {
	err = s.db.QueryRow(ctx, `
		UPDATE inbound_sources
		SET lease_owner = $2, lease_until = now() + ($3 * interval '1 second'),
		    lease_gen = lease_gen + 1, updated_at = now()
		WHERE id = $1 AND (lease_until IS NULL OR lease_until <= now() OR lease_owner = $2)
		RETURNING lease_gen`, sourceID, owner, ttl.Seconds()).Scan(&leaseGen)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("acquire imap lease: %w", err)
	}
	return leaseGen, true, nil
}

// RenewIMAPLease extends the lease held by owner at leaseGen. It
// returns false when the lease has been taken over (owner or
// generation no longer matches) — the caller must stop using the
// source immediately.
func (s *Store) RenewIMAPLease(ctx context.Context, sourceID, owner string, leaseGen int64, ttl time.Duration) (bool, error) {
	tag, err := s.db.Exec(ctx, `
		UPDATE inbound_sources
		SET lease_until = now() + ($4 * interval '1 second'), updated_at = now()
		WHERE id = $1 AND lease_owner = $2 AND lease_gen = $3 AND lease_until > now()`, sourceID, owner, leaseGen, ttl.Seconds())
	if err != nil {
		return false, fmt.Errorf("renew imap lease: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// ReleaseIMAPLease releases the lease if owner/leaseGen still hold it.
func (s *Store) ReleaseIMAPLease(ctx context.Context, sourceID, owner string, leaseGen int64) error {
	_, err := s.db.Exec(ctx, `
		UPDATE inbound_sources SET lease_owner = NULL, lease_until = NULL, updated_at = now()
		WHERE id = $1 AND lease_owner = $2 AND lease_gen = $3`, sourceID, owner, leaseGen)
	if err != nil {
		return fmt.Errorf("release imap lease: %w", err)
	}
	return nil
}

// UpdateIMAPRefreshTokenFenced persists rotated OAuth credentials only
// when the caller still holds lease generation leaseGen (as owner,
// unexpired) and the credential version is still
// expectedCredVersion. A concurrent credential edit (which bumps
// cred_version), a lease takeover (which bumps lease_gen), or a lease
// that has merely expired fences the write out, so a stale replica
// can never clobber newer credentials or a racing rotation.
func (s *Store) UpdateIMAPRefreshTokenFenced(ctx context.Context, sourceID string, owner string, leaseGen, expectedCredVersion int64, encryptedCreds []byte) (bool, error) {
	tag, err := s.db.Exec(ctx, `
		UPDATE inbound_sources
		SET credentials_encrypted = $5, cred_version = cred_version + 1, updated_at = now()
		WHERE id = $1 AND lease_owner = $2 AND lease_gen = $3 AND lease_until > now() AND cred_version = $4`, sourceID, owner, leaseGen, expectedCredVersion, encryptedCreds)
	if err != nil {
		return false, fmt.Errorf("update imap refresh token (fenced): %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// TouchInboundSource records a successful push through the source.
func (s *Store) TouchInboundSource(ctx context.Context, sourceID string) error {
	_, err := s.db.Exec(ctx, `UPDATE inbound_sources SET last_used_at = now() WHERE id = $1`, sourceID)
	if err != nil {
		return fmt.Errorf("touch inbound source: %w", err)
	}
	return nil
}
