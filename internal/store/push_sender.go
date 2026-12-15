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

// ErrPushSenderInUse means queued/sending messages or bound
// subscriptions still reference the push sender.
var ErrPushSenderInUse = errors.New("push sender has active messages or subscriptions")

// ErrPushSenderMismatch means a client-supplied sender_id disagrees
// with the subscription's bound sender.
var ErrPushSenderMismatch = errors.New("push sender does not match the subscription")

func validPushSenderKind(kind string) bool {
	return kind == "fcm" || kind == "apns" || kind == "ntfy" || kind == "gotify"
}

// PushSender is one FCM/APNs sending identity in a project.
// CredentialsEncrypted is sealed plaintext (see PushCredentials) and
// never returned by the API.
type PushSender struct {
	ID                   string
	ProjectID            string
	Kind                 string // fcm | apns
	Name                 string
	Enabled              bool
	CredentialsEncrypted []byte
	ConfigJSON           json.RawMessage
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

// PushCredentials is the plaintext inside PushSender.CredentialsEncrypted.
// FCM uses ServiceAccountEmail (ClientEmail accepted as an alias on
// write) + PrivateKey (PEM RSA) + optional TokenURI; APNs uses
// PrivateKey (PEM EC .p8) only.
type PushCredentials struct {
	ServiceAccountEmail string `json:"service_account_email,omitempty"`
	ClientEmail         string `json:"client_email,omitempty"`
	PrivateKey          string `json:"private_key,omitempty"`
	TokenURI            string `json:"token_uri,omitempty"`
	// ntfy / gotify kinds: a bearer access token (ntfy, gotify app
	// token) or a username/password Basic pair (ntfy only).
	Token    string `json:"token,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
}

// Email returns the FCM service-account email from either spelling.
func (c PushCredentials) Email() string {
	if c.ServiceAccountEmail != "" {
		return c.ServiceAccountEmail
	}
	return c.ClientEmail
}

func (c PushCredentials) Marshal() ([]byte, error) { return json.Marshal(c) }

func UnmarshalPushCredentials(plain []byte) (PushCredentials, error) {
	var c PushCredentials
	if len(plain) == 0 {
		return c, nil
	}
	if err := json.Unmarshal(plain, &c); err != nil {
		return PushCredentials{}, fmt.Errorf("push credentials: %w", err)
	}
	return c, nil
}

// PushSenderConfig is the decoded ConfigJSON. FCM reads ProjectID;
// APNs reads TeamID/KeyID/BundleID/Production.
type PushSenderConfig struct {
	ProjectID  string `json:"project_id,omitempty"`
	TeamID     string `json:"team_id,omitempty"`
	KeyID      string `json:"key_id,omitempty"`
	BundleID   string `json:"bundle_id,omitempty"`
	Production bool   `json:"production,omitempty"`
	// ntfy / gotify kinds: the self-hosted (or hosted) server origin.
	// ntfy also takes a default topic (the subscription endpoint is
	// the topic when neither message nor config sets one).
	ServerURL string `json:"server_url,omitempty"`
	Topic     string `json:"topic,omitempty"`
}

func ParsePushSenderConfig(raw json.RawMessage) PushSenderConfig {
	var c PushSenderConfig
	_ = json.Unmarshal(raw, &c)
	return c
}

const pushSenderColumns = `id, project_id, kind, name, enabled, credentials_encrypted, config_json, created_at, updated_at`

func scanPushSender(row pgx.Row) (PushSender, error) {
	var s PushSender
	err := row.Scan(&s.ID, &s.ProjectID, &s.Kind, &s.Name, &s.Enabled, &s.CredentialsEncrypted, &s.ConfigJSON, &s.CreatedAt, &s.UpdatedAt)
	return s, err
}

func (s *Store) CreatePushSender(ctx context.Context, snd PushSender, actor EventActor) (PushSender, error) {
	if !validPushSenderKind(snd.Kind) {
		return PushSender{}, fmt.Errorf("create push sender: kind %q", snd.Kind)
	}
	snd.ID = id.New("pushsnd")
	if len(snd.ConfigJSON) == 0 {
		snd.ConfigJSON = json.RawMessage("{}")
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return PushSender{}, fmt.Errorf("begin create push sender: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	err = tx.QueryRow(ctx, `
		INSERT INTO push_senders (id, project_id, kind, name, enabled, credentials_encrypted, config_json)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		RETURNING created_at, updated_at`, snd.ID, snd.ProjectID, snd.Kind, snd.Name, snd.Enabled,
		snd.CredentialsEncrypted, string(snd.ConfigJSON)).Scan(&snd.CreatedAt, &snd.UpdatedAt)
	if isUniqueViolation(err) {
		return PushSender{}, ErrExists
	}
	if err != nil {
		return PushSender{}, fmt.Errorf("create push sender: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, snd.ProjectID, "push_sender.created", "push_sender", snd.ID, map[string]any{
		"name": snd.Name, "kind": snd.Kind,
	}, actor); err != nil {
		return PushSender{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return PushSender{}, fmt.Errorf("commit create push sender: %w", err)
	}
	return snd, nil
}

func (s *Store) GetPushSender(ctx context.Context, projectID, senderID string) (PushSender, error) {
	snd, err := scanPushSender(s.db.QueryRow(ctx, `SELECT `+pushSenderColumns+` FROM push_senders WHERE project_id = $1 AND id = $2`, projectID, senderID))
	if errors.Is(err, pgx.ErrNoRows) {
		return PushSender{}, ErrNotFound
	}
	if err != nil {
		return PushSender{}, fmt.Errorf("read push sender: %w", err)
	}
	return snd, err
}

func (s *Store) ListPushSenders(ctx context.Context, projectID string) ([]PushSender, error) {
	rows, err := s.db.Query(ctx, `SELECT `+pushSenderColumns+` FROM push_senders WHERE project_id = $1 ORDER BY created_at, id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list push senders: %w", err)
	}
	defer rows.Close()
	var out []PushSender
	for rows.Next() {
		snd, err := scanPushSender(rows)
		if err != nil {
			return nil, fmt.Errorf("scan push sender: %w", err)
		}
		out = append(out, snd)
	}
	return out, rows.Err()
}

// UpdatePushSender writes the whole row (handler merges partial input).
func (s *Store) UpdatePushSender(ctx context.Context, projectID string, snd PushSender, actor EventActor) (PushSender, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return PushSender{}, fmt.Errorf("begin update push sender: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if len(snd.ConfigJSON) == 0 {
		snd.ConfigJSON = json.RawMessage("{}")
	}
	out, err := scanPushSender(tx.QueryRow(ctx, `
		UPDATE push_senders SET name = $3, enabled = $4,
			credentials_encrypted = $5, config_json = $6, updated_at = now()
		WHERE project_id = $1 AND id = $2
		RETURNING `+pushSenderColumns, projectID, snd.ID, snd.Name, snd.Enabled,
		snd.CredentialsEncrypted, string(snd.ConfigJSON)))
	if errors.Is(err, pgx.ErrNoRows) {
		return PushSender{}, ErrNotFound
	}
	if err != nil {
		return PushSender{}, fmt.Errorf("update push sender: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "push_sender.updated", "push_sender", out.ID, map[string]any{
		"name": out.Name, "kind": out.Kind, "enabled": out.Enabled,
	}, actor); err != nil {
		return PushSender{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return PushSender{}, fmt.Errorf("commit update push sender: %w", err)
	}
	return out, nil
}

// DeletePushSender refuses while queued/sending messages or bound
// subscriptions reference the sender (ErrPushSenderInUse); terminal
// history keeps the row's id dangling via ON DELETE SET NULL.
func (s *Store) DeletePushSender(ctx context.Context, projectID, senderID string, actor EventActor) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete push sender: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var active int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM push_messages WHERE sender_id = $1 AND status IN ('queued','sending')`, senderID).Scan(&active); err != nil {
		return fmt.Errorf("count active push messages: %w", err)
	}
	if active > 0 {
		return ErrPushSenderInUse
	}
	var subs int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM push_subscriptions WHERE sender_id = $1`, senderID).Scan(&subs); err != nil {
		return fmt.Errorf("count bound push subscriptions: %w", err)
	}
	if subs > 0 {
		return ErrPushSenderInUse
	}
	tag, err := tx.Exec(ctx, `DELETE FROM push_senders WHERE project_id = $1 AND id = $2`, projectID, senderID)
	if err != nil {
		return fmt.Errorf("delete push sender: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "push_sender.deleted", "push_sender", senderID, map[string]any{}, actor); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
