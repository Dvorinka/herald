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

// ErrSMSNotCancellable means the message is not in the queued state
// cancel accepts.
var ErrSMSNotCancellable = errors.New("sms message is not cancellable")

// ErrSMSInUse means queued/sending messages still reference the sender.
var ErrSMSInUse = errors.New("sms sender has active messages")

// ErrSMSNotResendable means the message is not in a finished state
// (sent, delivered or failed) that resend accepts.
var ErrSMSNotResendable = errors.New("sms message is not resendable")

// SMSRetryMaxAttempts bounds provider and device send attempts before a
// message lands in failed (simplified email retry semantics).
const SMSRetryMaxAttempts = 3

// SMSBackoff returns the retry delay after attempt n (1-based): 30s, 60s,
// growing x2, capped at 15m.
func SMSBackoff(attempt int) time.Duration {
	d := 30 * time.Second << max(0, attempt-1)
	if d > 15*time.Minute || d <= 0 {
		d = 15 * time.Minute
	}
	return d
}

// SMSSender is one SMS sending identity in a project: a provider account
// (twilio/http/sns/vonage) or an enrolled Android device.
// CredentialsEncrypted is sealed plaintext (see SMSCredentials) and never
// returned by the API; device TokenHash authenticates /v1/sms-gateway/* only.
type SMSSender struct {
	ID                   string
	ProjectID            string
	Kind                 string // twilio | http | android | sns | vonage
	Name                 string
	Enabled              bool
	FromNumber           *string
	CredentialsEncrypted []byte
	ConfigJSON           json.RawMessage
	TokenHash            []byte
	TokenPrefix          *string
	LastSeenAt           *time.Time
	LastSentAt           *time.Time
	BatteryPercent       *int
	SignalDBM            *int
	AppVersion           *string
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

// SMSCredentials is the plaintext inside SMSSender.CredentialsEncrypted.
// Twilio uses AccountSID/AuthToken; http uses APIKey (bearer, when
// ConfigJSON auth_style is "bearer" or unset) or Username/Password
// (basic, when auth_style is "basic"); sns uses AccessKeyID /
// SecretAccessKey (+ optional SessionToken for temporary credentials);
// vonage uses APIKey/APISecret (Basic Auth); android stores none.
type SMSCredentials struct {
	AccountSID      string `json:"account_sid,omitempty"`
	AuthToken       string `json:"auth_token,omitempty"`
	APIKey          string `json:"api_key,omitempty"`
	APISecret       string `json:"api_secret,omitempty"` // vonage only: SMS API secret
	Username        string `json:"username,omitempty"`
	Password        string `json:"password,omitempty"`
	AccessKeyID     string `json:"access_key_id,omitempty"`
	SecretAccessKey string `json:"secret_access_key,omitempty"`
	SessionToken    string `json:"session_token,omitempty"`
	CallbackSecret  string `json:"callback_secret,omitempty"`
}

func (c SMSCredentials) Marshal() ([]byte, error) { return json.Marshal(c) }

func UnmarshalSMSCredentials(plain []byte) (SMSCredentials, error) {
	var c SMSCredentials
	if len(plain) == 0 {
		return c, nil
	}
	if err := json.Unmarshal(plain, &c); err != nil {
		return SMSCredentials{}, fmt.Errorf("sms credentials: %w", err)
	}
	return c, nil
}

// SMSConfig is the decoded ConfigJSON. Unknown keys are preserved in Raw
// by callers that round-trip; the typed fields are the ones herald reads.
type SMSConfig struct {
	Endpoint           string `json:"endpoint,omitempty"`             // http only
	AuthStyle          string `json:"auth_style,omitempty"`           // http: bearer (default) | basic
	BaseURL            string `json:"base_url,omitempty"`             // twilio/sns API base override (tests, regional endpoints)
	MinIntervalSeconds int    `json:"min_interval_seconds,omitempty"` // android only, default 6
	Region             string `json:"region,omitempty"`               // sns only: AWS region of the SNS endpoint
	SMSType            string `json:"sms_type,omitempty"`             // sns only: transactional (default) | promotional
	MaxPrice           string `json:"max_price,omitempty"`            // sns only: optional AWS.SNS.SMS.MaxPrice passthrough (USD per message, e.g. "0.25")
	CallbackSecret     string `json:"callback_secret,omitempty"`      // vonage/telnyx/http: optional shared callback secret
	WebhookPublicKey   string `json:"webhook_public_key,omitempty"`   // telnyx only: base64 Ed25519 public key for webhook verification
	QuietHoursStart    string `json:"quiet_hours_start,omitempty"`    // HH:MM in QuietHoursTimezone
	QuietHoursEnd      string `json:"quiet_hours_end,omitempty"`      // HH:MM in QuietHoursTimezone
	QuietHoursTimezone string `json:"quiet_hours_timezone,omitempty"` // IANA zone; default UTC
}

func ParseSMSConfig(raw json.RawMessage) SMSConfig {
	var c SMSConfig
	_ = json.Unmarshal(raw, &c)
	if c.MinIntervalSeconds < 0 {
		c.MinIntervalSeconds = 0
	}
	return c
}

// MinInterval returns the android send interval (default 6s).
func (snd SMSSender) MinInterval() time.Duration {
	n := ParseSMSConfig(snd.ConfigJSON).MinIntervalSeconds
	if n == 0 {
		return 6 * time.Second
	}
	return time.Duration(n) * time.Second
}

func validSMSKind(k string) bool {
	return k == "twilio" || k == "http" || k == "android" || k == "sns" || k == "vonage" || k == "plivo" || k == "telnyx"
}

// SMSMessage is one queued SMS in the outbox. SenderID is nullable until
// assignment (suppressed messages with no enabled sender may stay null).
type SMSMessage struct {
	ID                string
	ProjectID         string
	SenderID          *string
	ToNumber          string
	Body              string
	MediaURLs         []string
	Status            string // queued sending sent delivered failed suppressed canceled
	Attempts          int
	NextAttemptAt     time.Time
	ProviderMessageID *string
	LastError         *string
	IdempotencyKey    *string
	IdempotencyHash   []byte
	ClaimedAt         *time.Time
	SentAt            *time.Time
	DeliveredAt       *time.Time
	Metadata          json.RawMessage
	CreatedAt         time.Time
	UpdatedAt         time.Time
	ScheduledAt       *time.Time
	TemplateID        *string
	TemplateVersion   *int
	Variables         json.RawMessage
	BroadcastID       *string
}

const smsSenderColumns = `id, project_id, kind, name, enabled, from_number, credentials_encrypted,
	config_json, token_hash, token_prefix, last_seen_at, last_sent_at, battery_percent, signal_dbm,
	app_version, created_at, updated_at`

func scanSMSSender(row pgx.Row) (SMSSender, error) {
	var s SMSSender
	err := row.Scan(&s.ID, &s.ProjectID, &s.Kind, &s.Name, &s.Enabled, &s.FromNumber, &s.CredentialsEncrypted,
		&s.ConfigJSON, &s.TokenHash, &s.TokenPrefix, &s.LastSeenAt, &s.LastSentAt, &s.BatteryPercent,
		&s.SignalDBM, &s.AppVersion, &s.CreatedAt, &s.UpdatedAt)
	if s.ConfigJSON == nil {
		s.ConfigJSON = json.RawMessage("{}")
	}
	return s, err
}

const smsMessageColumns = `id, project_id, sender_id, to_number, body, media_urls, status, attempts,
	next_attempt_at, provider_message_id, last_error, idempotency_key, idempotency_hash,
	claimed_at, sent_at, delivered_at, metadata, created_at, updated_at,
	scheduled_at, template_id, template_version, variables, broadcast_id`

func scanSMSMessage(row pgx.Row) (SMSMessage, error) {
	var m SMSMessage
	err := row.Scan(&m.ID, &m.ProjectID, &m.SenderID, &m.ToNumber, &m.Body, &m.MediaURLs, &m.Status, &m.Attempts,
		&m.NextAttemptAt, &m.ProviderMessageID, &m.LastError, &m.IdempotencyKey, &m.IdempotencyHash,
		&m.ClaimedAt, &m.SentAt, &m.DeliveredAt, &m.Metadata, &m.CreatedAt, &m.UpdatedAt,
		&m.ScheduledAt, &m.TemplateID, &m.TemplateVersion, &m.Variables, &m.BroadcastID)
	if m.Metadata == nil {
		m.Metadata = json.RawMessage("{}")
	}
	if m.MediaURLs == nil {
		m.MediaURLs = []string{}
	}
	if m.Variables == nil {
		m.Variables = json.RawMessage("{}")
	}
	return m, err
}

// --- senders ---

func (s *Store) CreateSMSSender(ctx context.Context, snd SMSSender, actor EventActor) (SMSSender, error) {
	if !validSMSKind(snd.Kind) {
		return SMSSender{}, fmt.Errorf("create sms sender: kind %q", snd.Kind)
	}
	snd.ID = id.New("smsnd")
	if len(snd.ConfigJSON) == 0 {
		snd.ConfigJSON = json.RawMessage("{}")
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SMSSender{}, fmt.Errorf("begin create sms sender: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	err = tx.QueryRow(ctx, `
		INSERT INTO sms_senders (id, project_id, kind, name, enabled, from_number, credentials_encrypted,
			config_json, token_hash, token_prefix)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		RETURNING created_at, updated_at`, snd.ID, snd.ProjectID, snd.Kind, snd.Name, snd.Enabled,
		snd.FromNumber, snd.CredentialsEncrypted, string(snd.ConfigJSON), snd.TokenHash, snd.TokenPrefix,
	).Scan(&snd.CreatedAt, &snd.UpdatedAt)
	if isUniqueViolation(err) {
		return SMSSender{}, ErrExists
	}
	if err != nil {
		return SMSSender{}, fmt.Errorf("create sms sender: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, snd.ProjectID, "sms_sender.created", "sms_sender", snd.ID, map[string]any{
		"name": snd.Name, "kind": snd.Kind,
	}, actor); err != nil {
		return SMSSender{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SMSSender{}, fmt.Errorf("commit create sms sender: %w", err)
	}
	return snd, nil
}

func (s *Store) GetSMSSender(ctx context.Context, projectID, senderID string) (SMSSender, error) {
	snd, err := scanSMSSender(s.db.QueryRow(ctx, `SELECT `+smsSenderColumns+` FROM sms_senders WHERE project_id = $1 AND id = $2`, projectID, senderID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SMSSender{}, ErrNotFound
	}
	if err != nil {
		return SMSSender{}, fmt.Errorf("read sms sender: %w", err)
	}
	return snd, err
}

func (s *Store) ListSMSSenders(ctx context.Context, projectID string) ([]SMSSender, error) {
	rows, err := s.db.Query(ctx, `SELECT `+smsSenderColumns+` FROM sms_senders WHERE project_id = $1 ORDER BY created_at, id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list sms senders: %w", err)
	}
	defer rows.Close()
	var out []SMSSender
	for rows.Next() {
		snd, err := scanSMSSender(rows)
		if err != nil {
			return nil, fmt.Errorf("scan sms sender: %w", err)
		}
		out = append(out, snd)
	}
	return out, rows.Err()
}

// FirstEnabledSMSSender returns the oldest enabled sender (assignment
// order when POST /v1/sms/messages names none).
func (s *Store) FirstEnabledSMSSender(ctx context.Context, projectID string) (SMSSender, error) {
	snd, err := scanSMSSender(s.db.QueryRow(ctx, `SELECT `+smsSenderColumns+` FROM sms_senders WHERE project_id = $1 AND enabled ORDER BY created_at, id LIMIT 1`, projectID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SMSSender{}, ErrNotFound
	}
	if err != nil {
		return SMSSender{}, fmt.Errorf("first sms sender: %w", err)
	}
	return snd, err
}

// SMSSenderByTokenHash resolves an enabled android sender by device-token
// hash. Unknown, revoked (non-android/rotated) and disabled senders all
// read as ErrNotFound so the gateway answers 404 uniformly.
func (s *Store) SMSSenderByTokenHash(ctx context.Context, tokenHash []byte) (SMSSender, error) {
	snd, err := scanSMSSender(s.db.QueryRow(ctx, `SELECT `+smsSenderColumns+` FROM sms_senders WHERE token_hash = $1 AND kind = 'android' AND enabled`, tokenHash))
	if errors.Is(err, pgx.ErrNoRows) {
		return SMSSender{}, ErrNotFound
	}
	if err != nil {
		return SMSSender{}, fmt.Errorf("read sms sender by token: %w", err)
	}
	return snd, err
}

// UpdateSMSSender writes the whole row (handler merges partial input).
func (s *Store) UpdateSMSSender(ctx context.Context, projectID string, snd SMSSender, actor EventActor) (SMSSender, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SMSSender{}, fmt.Errorf("begin update sms sender: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if len(snd.ConfigJSON) == 0 {
		snd.ConfigJSON = json.RawMessage("{}")
	}
	out, err := scanSMSSender(tx.QueryRow(ctx, `
		UPDATE sms_senders SET name = $3, enabled = $4, from_number = $5,
			credentials_encrypted = $6, config_json = $7, updated_at = now()
		WHERE project_id = $1 AND id = $2
		RETURNING `+smsSenderColumns, projectID, snd.ID, snd.Name, snd.Enabled, snd.FromNumber,
		snd.CredentialsEncrypted, string(snd.ConfigJSON)))
	if errors.Is(err, pgx.ErrNoRows) {
		return SMSSender{}, ErrNotFound
	}
	if err != nil {
		return SMSSender{}, fmt.Errorf("update sms sender: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "sms_sender.updated", "sms_sender", out.ID, map[string]any{
		"name": out.Name, "kind": out.Kind, "enabled": out.Enabled,
	}, actor); err != nil {
		return SMSSender{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SMSSender{}, fmt.Errorf("commit update sms sender: %w", err)
	}
	return out, nil
}

// DeleteSMSSender refuses while queued/sending messages reference the
// sender (ErrSMSInUse); terminal history keeps the row's id dangling via
// ON DELETE SET NULL.
func (s *Store) DeleteSMSSender(ctx context.Context, projectID, senderID string, actor EventActor) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete sms sender: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var active int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM sms_messages WHERE sender_id = $1 AND status IN ('queued','sending')`, senderID).Scan(&active); err != nil {
		return fmt.Errorf("count active sms messages: %w", err)
	}
	if active > 0 {
		return ErrSMSInUse
	}
	tag, err := tx.Exec(ctx, `DELETE FROM sms_senders WHERE project_id = $1 AND id = $2`, projectID, senderID)
	if err != nil {
		return fmt.Errorf("delete sms sender: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "sms_sender.deleted", "sms_sender", senderID, map[string]any{}, actor); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// RotateSMSToken replaces an android sender's device token; the old token
// stops resolving at once (the hash row is the only credential).
func (s *Store) RotateSMSToken(ctx context.Context, projectID, senderID string, tokenHash []byte, prefix string, actor EventActor) (SMSSender, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SMSSender{}, fmt.Errorf("begin rotate sms token: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	out, err := scanSMSSender(tx.QueryRow(ctx, `
		UPDATE sms_senders SET token_hash = $3, token_prefix = $4, updated_at = now()
		WHERE project_id = $1 AND id = $2 AND kind = 'android'
		RETURNING `+smsSenderColumns, projectID, senderID, tokenHash, prefix))
	if errors.Is(err, pgx.ErrNoRows) {
		return SMSSender{}, ErrNotFound
	}
	if err != nil {
		return SMSSender{}, fmt.Errorf("rotate sms token: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "sms_sender.token_rotated", "sms_sender", out.ID, map[string]any{}, actor); err != nil {
		return SMSSender{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SMSSender{}, fmt.Errorf("commit rotate sms token: %w", err)
	}
	return out, nil
}

// TouchSMSSenderHeartbeat records a device heartbeat (also from poll).
func (s *Store) TouchSMSSenderHeartbeat(ctx context.Context, senderID string, battery, signal *int, appVersion *string) error {
	_, err := s.db.Exec(ctx, `
		UPDATE sms_senders SET last_seen_at = now(),
			battery_percent = COALESCE($2, battery_percent),
			signal_dbm = COALESCE($3, signal_dbm),
			app_version = COALESCE($4, app_version), updated_at = now()
		WHERE id = $1`, senderID, battery, signal, appVersion)
	if err != nil {
		return fmt.Errorf("touch sms sender: %w", err)
	}
	return nil
}

// --- messages ---

type CreateSMSInput struct {
	ProjectID       string
	SenderID        *string
	ToNumber        string
	Body            string
	MediaURLs       []string
	IdempotencyKey  string
	IdempotencyHash []byte
	Metadata        json.RawMessage
	Suppressed      bool // pre-queue suppression check hit (handler-resolved)
	Actor           EventActor
	ScheduledAt     *time.Time
	TemplateID      *string
	TemplateVersion *int
	Variables       json.RawMessage
	BroadcastID     *string
	// DailyCap bounds how many live SMS rows a project may create per UTC
	// day; zero disables the cap. Checked in the same transaction as the
	// insert under a per-project/day advisory lock.
	DailyCap int
}

// ErrSMSDailyLimit signals HERALD_SMS_DAILY_CAP was reached for a project.
var ErrSMSDailyLimit = errors.New("sms daily cap reached")

// CountSMSMessagesSince counts every SMS row (including suppressed and
// canceled) a project created at or after since.
func (s *Store) CountSMSMessagesSince(ctx context.Context, projectID string, since time.Time) (int, error) {
	var n int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM sms_messages WHERE project_id = $1 AND created_at >= $2`, projectID, since).Scan(&n); err != nil {
		return 0, fmt.Errorf("count sms messages: %w", err)
	}
	return n, nil
}

// CountSMSHandedOffSince counts messages a provider accepted at or after
// since, the worker-side budget check before another handoff.
func (s *Store) CountSMSHandedOffSince(ctx context.Context, projectID string, since time.Time) (int, error) {
	var n int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM sms_messages WHERE project_id = $1 AND sent_at >= $2`, projectID, since).Scan(&n); err != nil {
		return 0, fmt.Errorf("count sms handed off: %w", err)
	}
	return n, nil
}

func (s *Store) smsByIdempotencyTx(ctx context.Context, tx pgx.Tx, projectID, key string, hash []byte) (SMSMessage, bool, error) {
	m, err := scanSMSMessage(tx.QueryRow(ctx, `SELECT `+smsMessageColumns+` FROM sms_messages WHERE project_id = $1 AND idempotency_key = $2`, projectID, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return SMSMessage{}, false, nil
	}
	if err != nil {
		return SMSMessage{}, false, fmt.Errorf("read sms idempotency key: %w", err)
	}
	if len(hash) > 0 && len(m.IdempotencyHash) > 0 && string(m.IdempotencyHash) != string(hash) {
		return SMSMessage{}, false, ErrIdempotencyConflict
	}
	return m, true, nil
}

// FindIdempotentSMS is the read-only pre-check (race covered again in the
// create transaction, mirroring emails).
func (s *Store) FindIdempotentSMS(ctx context.Context, projectID, key string, hash []byte) (SMSMessage, bool, error) {
	if key == "" {
		return SMSMessage{}, false, nil
	}
	m, err := scanSMSMessage(s.db.QueryRow(ctx, `SELECT `+smsMessageColumns+` FROM sms_messages WHERE project_id = $1 AND idempotency_key = $2`, projectID, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return SMSMessage{}, false, nil
	}
	if err != nil {
		return SMSMessage{}, false, fmt.Errorf("read sms idempotency key: %w", err)
	}
	if len(hash) > 0 && len(m.IdempotencyHash) > 0 && string(m.IdempotencyHash) != string(hash) {
		return SMSMessage{}, false, ErrIdempotencyConflict
	}
	return m, true, nil
}

func (s *Store) CreateSMSMessage(ctx context.Context, in CreateSMSInput) (SMSMessage, bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SMSMessage{}, false, fmt.Errorf("begin create sms message: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if in.IdempotencyKey != "" {
		existing, found, err := s.smsByIdempotencyTx(ctx, tx, in.ProjectID, in.IdempotencyKey, in.IdempotencyHash)
		if err != nil {
			return SMSMessage{}, false, err
		}
		if found {
			return existing, true, nil
		}
	}
	dailyCap, err := dailyCapTx(ctx, tx, in.ProjectID, "sms_daily_limit", in.DailyCap)
	if err != nil {
		return SMSMessage{}, false, err
	}
	if dailyCap > 0 {
		dayStart := time.Now().UTC().Truncate(24 * time.Hour)
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "sms_daily|"+in.ProjectID+"|"+dayStart.Format("2006-01-02")); err != nil {
			return SMSMessage{}, false, fmt.Errorf("lock sms daily cap: %w", err)
		}
		var today int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM sms_messages WHERE project_id = $1 AND created_at >= $2`, in.ProjectID, dayStart).Scan(&today); err != nil {
			return SMSMessage{}, false, fmt.Errorf("count sms daily cap: %w", err)
		}
		if today >= dailyCap {
			return SMSMessage{}, false, ErrSMSDailyLimit
		}
	}
	status := "queued"
	typ := "sms.queued"
	nextAt := time.Now()
	scheduledAt := in.ScheduledAt
	if in.Suppressed {
		status = "suppressed"
		typ = "sms.suppressed"
		scheduledAt = nil
	} else if scheduledAt != nil && scheduledAt.After(time.Now()) {
		status = "scheduled"
		typ = "sms.scheduled"
		nextAt = *scheduledAt
	}
	variables := in.Variables
	if len(variables) == 0 {
		variables = json.RawMessage("{}")
	}
	m := SMSMessage{
		ID: id.New("sms"), ProjectID: in.ProjectID, SenderID: in.SenderID,
		ToNumber: in.ToNumber, Body: in.Body, MediaURLs: in.MediaURLs, Status: status,
		NextAttemptAt: nextAt, Metadata: in.Metadata, ScheduledAt: scheduledAt,
		TemplateID: in.TemplateID, TemplateVersion: in.TemplateVersion, Variables: variables, BroadcastID: in.BroadcastID,
	}
	if m.MediaURLs == nil {
		m.MediaURLs = []string{}
	}
	if len(m.Metadata) == 0 {
		m.Metadata = json.RawMessage("{}")
	}
	var idemKey *string
	if in.IdempotencyKey != "" {
		idemKey = &in.IdempotencyKey
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO sms_messages (id, project_id, sender_id, to_number, body, media_urls, status, next_attempt_at,
			idempotency_key, idempotency_hash, metadata, scheduled_at, template_id, template_version, variables, broadcast_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
		RETURNING created_at, updated_at`, m.ID, m.ProjectID, in.SenderID, m.ToNumber, m.Body, m.MediaURLs, status,
		nextAt, idemKey, in.IdempotencyHash, string(m.Metadata), in.ScheduledAt, in.TemplateID, in.TemplateVersion, string(variables), in.BroadcastID).Scan(&m.CreatedAt, &m.UpdatedAt)
	if isUniqueViolation(err) && idemKey != nil {
		// Lost an idempotency race: read the winner in a fresh tx by
		// rolling back via returning a sentinel the caller handles by
		// re-reading. Rollback here, then query outside.
		_ = tx.Rollback(ctx)
		w, found, ferr := s.FindIdempotentSMS(ctx, in.ProjectID, *idemKey, in.IdempotencyHash)
		if ferr != nil {
			return SMSMessage{}, false, ferr
		}
		if found {
			return w, true, nil
		}
		return SMSMessage{}, false, ErrIdempotencyConflict
	}
	if err != nil {
		return SMSMessage{}, false, fmt.Errorf("create sms message: %w", err)
	}
	data := map[string]any{"to": m.ToNumber, "status": status}
	if in.SenderID != nil {
		data["sender_id"] = *in.SenderID
	}
	// A resend copies its source's metadata with resend_of rewritten to
	// the source id; surface that link (and a reply's reply_to) on the
	// audit event too.
	var metaObj map[string]any
	if json.Unmarshal(m.Metadata, &metaObj) == nil {
		if ro, ok := metaObj["resend_of"].(string); ok && ro != "" {
			data["resend_of"] = ro
		}
		if rt, ok := metaObj["reply_to"].(string); ok && rt != "" {
			data["reply_to"] = rt
		}
	}
	if len(m.MediaURLs) > 0 {
		data["media_urls"] = m.MediaURLs
	}
	if in.ScheduledAt != nil && status == "scheduled" {
		data["scheduled_at"] = in.ScheduledAt.UTC().Format(time.RFC3339Nano)
	}
	if in.TemplateID != nil {
		data["template_id"] = *in.TemplateID
	}
	if in.BroadcastID != nil {
		data["broadcast_id"] = *in.BroadcastID
	}
	if _, err := insertEventActorTx(ctx, tx, in.ProjectID, typ, "sms_message", m.ID, data, in.Actor); err != nil {
		return SMSMessage{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SMSMessage{}, false, fmt.Errorf("commit create sms message: %w", err)
	}
	m.IdempotencyKey = idemKey
	m.IdempotencyHash = in.IdempotencyHash
	return m, false, nil
}

func (s *Store) GetSMSMessage(ctx context.Context, projectID, messageID string) (SMSMessage, error) {
	m, err := scanSMSMessage(s.db.QueryRow(ctx, `SELECT `+smsMessageColumns+` FROM sms_messages WHERE project_id = $1 AND id = $2`, projectID, messageID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SMSMessage{}, ErrNotFound
	}
	if err != nil {
		return SMSMessage{}, fmt.Errorf("read sms message: %w", err)
	}
	return m, err
}

type SMSFilter struct {
	Status   string
	SenderID string
	To       string
	// Q is a case-insensitive substring match over the number, body and
	// sender name.
	Q string
}

func (s *Store) ListSMSMessages(ctx context.Context, projectID string, f SMSFilter, cursor string, limit int) ([]SMSMessage, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{projectID}
	where := "project_id = $1"
	if f.Status != "" {
		args = append(args, f.Status)
		where += fmt.Sprintf(" AND status = $%d", len(args))
	}
	if f.SenderID != "" {
		args = append(args, f.SenderID)
		where += fmt.Sprintf(" AND sender_id = $%d", len(args))
	}
	if f.To != "" {
		args = append(args, f.To)
		where += fmt.Sprintf(" AND to_number = $%d", len(args))
	}
	if f.Q != "" {
		args = append(args, likeContains(f.Q))
		n := len(args)
		digits := DigitsOnly(f.Q)
		if len(digits) >= 3 {
			args = append(args, "%"+digits+"%")
			d := len(args)
			where += fmt.Sprintf(` AND (to_number ILIKE $%d OR regexp_replace(to_number, '[^0-9]', '', 'g') LIKE $%d OR body ILIKE $%d OR EXISTS (
				SELECT 1 FROM sms_senders s WHERE s.id = sms_messages.sender_id AND s.project_id = $1 AND s.name ILIKE $%d))`, n, d, n, n)
		} else {
			where += fmt.Sprintf(` AND (to_number ILIKE $%d OR body ILIKE $%d OR EXISTS (
				SELECT 1 FROM sms_senders s WHERE s.id = sms_messages.sender_id AND s.project_id = $1 AND s.name ILIKE $%d))`, n, n, n)
		}
	}
	if cursor != "" {
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sms_messages WHERE project_id = $1 AND id = $2)`, projectID, cursor).Scan(&exists); err != nil {
			return nil, "", err
		}
		if !exists {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, cursor)
		where += fmt.Sprintf(" AND id < $%d", len(args))
	}
	args = append(args, limit+1)
	q := `SELECT ` + smsMessageColumns + ` FROM sms_messages WHERE ` + where + fmt.Sprintf(` ORDER BY id DESC LIMIT $%d`, len(args))
	rows, err := s.db.Query(ctx, q, args...)
	if err != nil {
		return nil, "", fmt.Errorf("list sms messages: %w", err)
	}
	defer rows.Close()
	var out []SMSMessage
	for rows.Next() {
		m, err := scanSMSMessage(rows)
		if err != nil {
			return nil, "", fmt.Errorf("scan sms message: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		next = out[limit-1].ID
		out = out[:limit]
	}
	return out, next, nil
}

// CancelSMSMessage: only queued -> canceled (else ErrSMSNotCancellable).
func (s *Store) CancelSMSMessage(ctx context.Context, projectID, messageID string, actor EventActor) (SMSMessage, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SMSMessage{}, fmt.Errorf("begin cancel sms: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	m, err := scanSMSMessage(tx.QueryRow(ctx, `SELECT `+smsMessageColumns+` FROM sms_messages WHERE project_id = $1 AND id = $2 FOR UPDATE`, projectID, messageID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SMSMessage{}, ErrNotFound
	}
	if err != nil {
		return SMSMessage{}, err
	}
	if m.Status != "queued" && m.Status != "scheduled" {
		return SMSMessage{}, ErrSMSNotCancellable
	}
	if _, err := tx.Exec(ctx, `UPDATE sms_messages SET status = 'canceled', updated_at = now() WHERE id = $1`, m.ID); err != nil {
		return SMSMessage{}, err
	}
	detail := "Canceled by the API while queued"
	if m.Status == "scheduled" {
		detail = "Canceled by the API while scheduled"
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "sms.canceled", "sms_message", m.ID, map[string]any{"detail": detail}, actor); err != nil {
		return SMSMessage{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SMSMessage{}, fmt.Errorf("commit cancel sms: %w", err)
	}
	m.Status = "canceled"
	return m, nil
}

// ReclaimExpiredSMS returns sending messages whose lease expired to
// queued, attempts unchanged: a device/worker that died mid-send may
// already have sent — requeue risks a duplicate SMS but never loses one
// (documented double-send risk, mirrors email claim reclaim).
func (s *Store) ReclaimExpiredSMS(ctx context.Context, lease time.Duration) (int64, error) {
	tag, err := s.db.Exec(ctx, `
		UPDATE sms_messages SET status = 'queued', claimed_at = NULL, updated_at = now()
		WHERE status = 'sending' AND claimed_at < now() - $1::interval`, lease.String())
	if err != nil {
		return 0, fmt.Errorf("reclaim sms: %w", err)
	}
	return tag.RowsAffected(), nil
}

// ClaimSMSForDevice atomically claims the next queued message for one
// android sender, honoring min_interval since the last completed send.
// Attempts are not incremented at claim (only on result). The interval
// is read from the sender's config_json in SQL (default 6s) so the claim
// stays one atomic statement.
func (s *Store) ClaimSMSForDevice(ctx context.Context, senderID string) (SMSMessage, bool, error) {
	m, err := scanSMSMessage(s.db.QueryRow(ctx, `
		UPDATE sms_messages SET status = 'sending', claimed_at = now(), updated_at = now()
		WHERE id = (
			SELECT m.id FROM sms_messages m
			JOIN sms_senders snd ON snd.id = m.sender_id
			WHERE m.sender_id = $1 AND m.status = 'queued' AND m.next_attempt_at <= now()
			  AND snd.enabled
			  AND (snd.last_sent_at IS NULL OR snd.last_sent_at <= now()
					- (COALESCE(NULLIF(snd.config_json->>'min_interval_seconds','')::int, 6) || ' seconds')::interval)
			ORDER BY m.created_at, m.id
			FOR UPDATE OF m SKIP LOCKED
			LIMIT 1)
		RETURNING `+smsMessageColumns, senderID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SMSMessage{}, false, nil
	}
	if err != nil {
		return SMSMessage{}, false, fmt.Errorf("claim sms for device: %w", err)
	}
	return m, true, nil
}

// ClaimSMSProviderBatch claims queued provider-kind messages (claim+send
// happens in-process in the worker). Attempts increment at outcome time.
func (s *Store) ClaimSMSProviderBatch(ctx context.Context, limit int) ([]SMSMessage, error) {
	if limit <= 0 {
		limit = 10
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin claim sms provider batch: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var out []SMSMessage
	for len(out) < limit {
		m, err := scanSMSMessage(tx.QueryRow(ctx, `
			UPDATE sms_messages SET status = 'sending', claimed_at = now(), updated_at = now()
			WHERE id = (
				SELECT m.id FROM sms_messages m
				JOIN sms_senders snd ON snd.id = m.sender_id
				WHERE m.status = 'queued' AND m.next_attempt_at <= now()
				  AND snd.enabled AND snd.kind <> 'android'
				  AND (snd.last_sent_at IS NULL OR snd.last_sent_at <= now()
						- (COALESCE(NULLIF(snd.config_json->>'min_interval_seconds','')::int, 0) || ' seconds')::interval)
				  AND (COALESCE(NULLIF(snd.config_json->>'min_interval_seconds','')::int, 0) <= 0
						OR NOT EXISTS (SELECT 1 FROM sms_messages active
							WHERE active.sender_id = m.sender_id AND active.status = 'sending'))
				ORDER BY m.created_at, m.id
				FOR UPDATE OF m SKIP LOCKED
				LIMIT 1)
			RETURNING `+smsMessageColumns))
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("claim sms provider batch: %w", err)
		}
		out = append(out, m)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit claim sms provider batch: %w", err)
	}
	return out, nil
}

// SMSOutcome is one send attempt's recorded result.
type SMSOutcome struct {
	MessageID string
	// Sent, Transient or Permanent; exactly one.
	Sent      bool
	Transient bool
	Permanent bool
	// Suppress, when set with Permanent, inserts a type='sms' suppression
	// for the number (provider permanent recipient rejection).
	Suppress          bool
	ProviderMessageID string
	ErrorDetail       string
}

// RecordSMSOutcome writes one attempt's outcome and its event in a tx.
// sent -> sent (+sent_at, sender last_sent_at); transient -> queued with
// backoff until attempts hit SMSRetryMaxAttempts, then failed; permanent
// -> failed (+ optional suppression). Attempts increment here.
func (s *Store) RecordSMSOutcome(ctx context.Context, oc SMSOutcome) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin sms outcome: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	m, err := scanSMSMessage(tx.QueryRow(ctx, `SELECT `+smsMessageColumns+` FROM sms_messages WHERE id = $1 FOR UPDATE`, oc.MessageID))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	attempts := m.Attempts + 1
	now := time.Now()
	status := "failed"
	typ := "sms.failed"
	var nextAttempt *time.Time
	if oc.Sent {
		status, typ = "sent", "sms.sent"
		nextAttempt = &now
	} else if oc.Transient && attempts < SMSRetryMaxAttempts {
		status, typ = "queued", "sms.failed"
		t := now.Add(SMSBackoff(attempts))
		nextAttempt = &t
	}
	providerID := m.ProviderMessageID
	if oc.ProviderMessageID != "" {
		providerID = &oc.ProviderMessageID
	}
	lastErr := m.LastError
	if oc.ErrorDetail != "" {
		lastErr = &oc.ErrorDetail
	}
	var sentAt *time.Time
	if oc.Sent {
		sentAt = &now
	}
	tag, err := tx.Exec(ctx, `
		UPDATE sms_messages SET status = $2, attempts = $3,
			next_attempt_at = COALESCE($4, next_attempt_at),
			provider_message_id = $5, last_error = $6, claimed_at = NULL,
			sent_at = COALESCE($7, sent_at), updated_at = now()
		WHERE id = $1 AND status = 'sending'`, m.ID, status, attempts, nextAttempt, providerID, lastErr, sentAt)
	if err != nil {
		return fmt.Errorf("record sms outcome: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrSMSNotCancellable // not in sending state anymore
	}
	if oc.Sent && m.SenderID != nil {
		if _, err := tx.Exec(ctx, `UPDATE sms_senders SET last_sent_at = now() WHERE id = $1`, *m.SenderID); err != nil {
			return fmt.Errorf("stamp sms sender: %w", err)
		}
	}
	if oc.Permanent && oc.Suppress {
		if err := insertSMSSuppressionTx(ctx, tx, m.ProjectID, m.ToNumber, oc.ErrorDetail); err != nil {
			return err
		}
	}
	data := map[string]any{"to": m.ToNumber, "attempts": attempts, "status": status}
	if oc.ErrorDetail != "" {
		data["error"] = oc.ErrorDetail
	}
	if oc.ProviderMessageID != "" {
		data["provider_message_id"] = oc.ProviderMessageID
	}
	if m.SenderID != nil {
		data["sender_id"] = *m.SenderID
	}
	if _, err := insertEventTx(ctx, tx, m.ProjectID, typ, "sms_message", m.ID, data); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func smsSuppressReason(detail string) string {
	if detail != "" {
		return "sms provider permanent rejection: " + detail
	}
	return "sms provider permanent rejection"
}

// insertSMSSuppressionTx records a type='sms' suppression for a number
// (shared by the worker's permanent-rejection path and provider status
// callbacks reporting a permanent recipient error).
func insertSMSSuppressionTx(ctx context.Context, tx pgx.Tx, projectID, number, detail string) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO suppressions (id, project_id, type, address, reason)
		VALUES ($1, $2, 'sms', $3, $4)
		ON CONFLICT DO NOTHING`, id.New("sup"), projectID, number, smsSuppressReason(detail)); err != nil {
		return fmt.Errorf("suppress sms number: %w", err)
	}
	return nil
}

// MarkSMSSuppressed lands a claimed message in suppressed (+event) when
// the worker's re-check hits a suppression. Attempts unchanged.
func (s *Store) MarkSMSSuppressed(ctx context.Context, messageID string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin sms suppressed: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	m, err := scanSMSMessage(tx.QueryRow(ctx, `SELECT `+smsMessageColumns+` FROM sms_messages WHERE id = $1 FOR UPDATE`, messageID))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE sms_messages SET status = 'suppressed', claimed_at = NULL, updated_at = now() WHERE id = $1 AND status = 'sending'`, m.ID); err != nil {
		return err
	}
	if _, err := insertEventTx(ctx, tx, m.ProjectID, "sms.suppressed", "sms_message", m.ID, map[string]any{"to": m.ToNumber, "status": "suppressed"}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// CompleteSMSDeviceResult applies a gateway result. Only the claiming
// device (this sender) may complete a sending message assigned to it;
// anything else is ErrSMSNotCancellable (409 at the API). last_sent_at
// stamps on any completion (the interval gates send completion).
func (s *Store) CompleteSMSDeviceResult(ctx context.Context, senderID, messageID string, sent bool, errDetail, providerID string) (SMSMessage, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SMSMessage{}, fmt.Errorf("begin sms device result: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	m, err := scanSMSMessage(tx.QueryRow(ctx, `SELECT `+smsMessageColumns+` FROM sms_messages WHERE id = $1 FOR UPDATE`, messageID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SMSMessage{}, ErrNotFound
	}
	if err != nil {
		return SMSMessage{}, err
	}
	if m.Status != "sending" || m.SenderID == nil || *m.SenderID != senderID {
		return SMSMessage{}, ErrSMSNotCancellable
	}
	attempts := m.Attempts + 1
	now := time.Now()
	status, typ := "sent", "sms.sent"
	var nextAttempt *time.Time
	var sentAt *time.Time
	if sent {
		sentAt = &now
		nextAttempt = &now
	} else {
		typ = "sms.failed"
		if attempts < SMSRetryMaxAttempts {
			status = "queued"
			t := now.Add(SMSBackoff(attempts))
			nextAttempt = &t
		} else {
			status = "failed"
		}
	}
	var provPtr *string
	if providerID != "" {
		provPtr = &providerID
	}
	var errPtr *string
	if errDetail != "" {
		errPtr = &errDetail
	}
	if _, err := tx.Exec(ctx, `
		UPDATE sms_messages SET status = $2, attempts = $3,
			next_attempt_at = COALESCE($4, next_attempt_at),
			provider_message_id = COALESCE($5, provider_message_id),
			last_error = $6, claimed_at = NULL, sent_at = COALESCE($7, sent_at),
			updated_at = now()
		WHERE id = $1`, m.ID, status, attempts, nextAttempt, provPtr, errPtr, sentAt); err != nil {
		return SMSMessage{}, fmt.Errorf("complete sms device result: %w", err)
	}
	// Any completion stamps last_sent_at: the interval is since the last
	// send completed, success or failure.
	if _, err := tx.Exec(ctx, `UPDATE sms_senders SET last_sent_at = now() WHERE id = $1`, senderID); err != nil {
		return SMSMessage{}, err
	}
	data := map[string]any{"to": m.ToNumber, "attempts": attempts, "status": status, "sender_id": senderID}
	if errDetail != "" {
		data["error"] = errDetail
	}
	if providerID != "" {
		data["provider_message_id"] = providerID
	}
	if _, err := insertEventTx(ctx, tx, m.ProjectID, typ, "sms_message", m.ID, data); err != nil {
		return SMSMessage{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SMSMessage{}, fmt.Errorf("commit sms device result: %w", err)
	}
	m.Status, m.Attempts = status, attempts
	if provPtr != nil {
		m.ProviderMessageID = provPtr
	}
	if errPtr != nil {
		m.LastError = errPtr
	}
	if sentAt != nil {
		m.SentAt = sentAt
	}
	return m, nil
}

// --- provider delivery receipts (Twilio/Vonage status callbacks) ---

// smsPermanentTwilioCodes are Twilio's documented delivery error codes
// that mean the destination itself can never receive this message
// (unknown/invalid handset class), kept conservative: codes that are
// transient (30001 queue overflow, 30003 unreachable handset) or
// account-level (30002 suspended) suppress nothing. A callback carrying
// one of these creates a type='sms' suppression, mirroring the worker's
// send-time permanent path (21211-class codes).
var smsPermanentTwilioCodes = map[string]bool{
	"30006": true, // unknown destination handset
	"30007": true, // message to an invalid destination number
	"21610": true, // destination opted out (STOP) on a long code
	"21614": true, // destination is not a mobile number
}

// SMSProviderStatusInput is one provider status callback, already
// authenticated and sender-resolved by the handler. Status is the
// provider's raw value (Twilio: queued, sending, sent, delivered,
// failed, undelivered; Vonage: accepted, buffered, delivered, expired,
// failed, rejected, unknown — the handler maps rejected/expired to
// failed before calling, and the store accepts those aliases too).
type SMSProviderStatusInput struct {
	SenderID          string
	ProviderMessageID string
	Status            string
	ErrorCode         string
	ErrorMessage      string
	// Provider names the callback source in error detail ("vonage");
	// empty means twilio (the original callback's detail prefix).
	Provider string
	// SuppressRecipient asks the store to suppress the number when a
	// failed transition carries it: the handler's provider-specific
	// permanent-recipient err-code judgement (Vonage DLR err-codes).
	// Twilio's permanent codes are judged store-side as before.
	SuppressRecipient bool
}

// ApplySMSProviderStatus resolves the message by (sender_id,
// provider_message_id) and applies the receipt transition in one
// transaction. found is false when no message matches (the handler
// answers 200 and ignores it — callback races are normal).
//
// Mapping (terminal states delivered/failed/suppressed/canceled are
// sticky; nothing regresses out of them, and duplicates emit no second
// event):
//   - delivered: sent/sending/queued -> delivered (+delivered_at,
//     sms.delivered event); already delivered/failure-terminal ignored.
//   - read (RCS/WhatsApp only): behaves like delivered when not yet
//     terminal and additionally writes one sms.read event.
//   - failed/undelivered (Vonage aliases rejected/expired): non-terminal
//     -> failed (+sms.failed event with the error detail; a permanent
//     recipient code also suppresses the number); already
//     failed/delivered ignored.
//   - sent (Vonage alias accepted): stamps sent_at when missing and
//     nothing else — the worker's
//     outcome owns the sending->sent edge, so a racing sent callback
//     must not steal it.
//   - queued/sending/unknown: no-op.
func (s *Store) ApplySMSProviderStatus(ctx context.Context, in SMSProviderStatusInput) (SMSMessage, bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SMSMessage{}, false, fmt.Errorf("begin sms provider status: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	m, err := scanSMSMessage(tx.QueryRow(ctx, `SELECT `+smsMessageColumns+` FROM sms_messages
		WHERE sender_id = $1 AND provider_message_id = $2 FOR UPDATE`, in.SenderID, in.ProviderMessageID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SMSMessage{}, false, nil
	}
	if err != nil {
		return SMSMessage{}, false, fmt.Errorf("read sms message by provider id: %w", err)
	}
	now := time.Now()
	terminal := func(st string) bool {
		switch st {
		case "delivered", "failed", "suppressed", "canceled":
			return true
		}
		return false
	}
	provider := in.Provider
	if provider == "" {
		provider = "twilio"
	}
	detail := ""
	switch {
	case in.ErrorCode != "" && in.ErrorMessage != "":
		detail = provider + " " + in.ErrorCode + ": " + in.ErrorMessage
	case in.ErrorCode != "":
		detail = provider + " " + in.ErrorCode
	case in.ErrorMessage != "":
		detail = provider + ": " + in.ErrorMessage
	}
	switch in.Status {
	case "read":
		// RCS/WhatsApp read receipts (recipient-enabled only). "read" implies
		// delivered, so an unread message also moves to delivered; the event
		// is written once however many provider callbacks repeat it.
		if !terminal(m.Status) {
			if _, err := tx.Exec(ctx, `
				UPDATE sms_messages SET status = 'delivered', delivered_at = COALESCE(delivered_at, $2),
					sent_at = COALESCE(sent_at, $2), claimed_at = NULL, updated_at = now()
				WHERE id = $1`, m.ID, now); err != nil {
				return SMSMessage{}, false, fmt.Errorf("mark sms delivered on read: %w", err)
			}
			if _, err := insertEventTx(ctx, tx, m.ProjectID, "sms.delivered", "sms_message", m.ID, map[string]any{
				"to": m.ToNumber, "status": "delivered", "sender_id": in.SenderID,
				"provider_message_id": in.ProviderMessageID,
			}); err != nil {
				return SMSMessage{}, false, err
			}
			m.Status = "delivered"
			if m.DeliveredAt == nil {
				m.DeliveredAt = &now
			}
			if m.SentAt == nil {
				m.SentAt = &now
			}
		}
		var seen bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM events WHERE project_id = $1 AND subject_id = $2 AND type = 'sms.read'
		)`, m.ProjectID, m.ID).Scan(&seen); err != nil {
			return SMSMessage{}, false, fmt.Errorf("check existing sms read event: %w", err)
		}
		if !seen {
			if _, err := insertEventTx(ctx, tx, m.ProjectID, "sms.read", "sms_message", m.ID, map[string]any{
				"to": m.ToNumber, "status": "read", "sender_id": in.SenderID,
				"provider_message_id": in.ProviderMessageID,
			}); err != nil {
				return SMSMessage{}, false, err
			}
		}
	case "delivered":
		if terminal(m.Status) {
			break
		}
		if _, err := tx.Exec(ctx, `
			UPDATE sms_messages SET status = 'delivered', delivered_at = COALESCE(delivered_at, $2),
				sent_at = COALESCE(sent_at, $2), claimed_at = NULL, updated_at = now()
			WHERE id = $1`, m.ID, now); err != nil {
			return SMSMessage{}, false, fmt.Errorf("mark sms delivered: %w", err)
		}
		if _, err := insertEventTx(ctx, tx, m.ProjectID, "sms.delivered", "sms_message", m.ID, map[string]any{
			"to": m.ToNumber, "status": "delivered", "sender_id": in.SenderID,
			"provider_message_id": in.ProviderMessageID,
		}); err != nil {
			return SMSMessage{}, false, err
		}
		m.Status = "delivered"
		m.DeliveredAt = &now
		if m.SentAt == nil {
			m.SentAt = &now
		}
	case "failed", "undelivered", "rejected", "expired":
		if terminal(m.Status) {
			break
		}
		var errPtr *string
		if detail != "" {
			errPtr = &detail
		}
		if _, err := tx.Exec(ctx, `
			UPDATE sms_messages SET status = 'failed', last_error = $2, claimed_at = NULL, updated_at = now()
			WHERE id = $1`, m.ID, errPtr); err != nil {
			return SMSMessage{}, false, fmt.Errorf("mark sms failed by provider: %w", err)
		}
		if in.SuppressRecipient || smsPermanentTwilioCodes[in.ErrorCode] {
			if err := insertSMSSuppressionTx(ctx, tx, m.ProjectID, m.ToNumber, detail); err != nil {
				return SMSMessage{}, false, err
			}
		}
		data := map[string]any{
			"to": m.ToNumber, "status": "failed", "sender_id": in.SenderID,
			"provider_message_id": in.ProviderMessageID, "provider_status": in.Status,
		}
		if detail != "" {
			data["error"] = detail
		}
		if in.ErrorCode != "" {
			data["error_code"] = in.ErrorCode
		}
		if _, err := insertEventTx(ctx, tx, m.ProjectID, "sms.failed", "sms_message", m.ID, data); err != nil {
			return SMSMessage{}, false, err
		}
		m.Status = "failed"
		m.LastError = errPtr
	case "sent", "accepted":
		if terminal(m.Status) || m.SentAt != nil {
			break
		}
		if _, err := tx.Exec(ctx, `
			UPDATE sms_messages SET sent_at = $2, updated_at = now() WHERE id = $1`, m.ID, now); err != nil {
			return SMSMessage{}, false, fmt.Errorf("stamp sms sent_at: %w", err)
		}
		m.SentAt = &now
	default:
		// queued/sending/unknown: acknowledged, no state change.
	}
	if err := tx.Commit(ctx); err != nil {
		return SMSMessage{}, false, fmt.Errorf("commit sms provider status: %w", err)
	}
	return m, true, nil
}
