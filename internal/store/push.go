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

// ErrPushNotCancellable means the message is not in the queued state
// cancel accepts.
var ErrPushNotCancellable = errors.New("push message is not cancellable")

// ErrPushInUse means queued/sending messages still reference the subscription.
var ErrPushInUse = errors.New("push subscription has active messages")

// ErrPushGone means the subscription is known gone (404/410 from the push
// service); new sends to it are refused at queue time.
var ErrPushGone = errors.New("push subscription is gone")

// PushRetryMaxAttempts bounds delivery attempts before a message lands in failed.
const PushRetryMaxAttempts = 3

// PushBackoff returns the retry delay after attempt n (1-based): 30s, 60s,
// growing x2, capped at 15m (mirrors SMSBackoff).
func PushBackoff(attempt int) time.Duration {
	d := 30 * time.Second << max(0, attempt-1)
	if d > 15*time.Minute || d <= 0 {
		d = 15 * time.Minute
	}
	return d
}

// PushSubscription is one browser push subscription. KeysEncrypted is the
// sealed {p256dh, auth} blob (subscription keys grant send capability, so
// they are credentials); the API never returns it. Endpoint is shown (it
// identifies the device's push service, like a delivery address).
type PushSubscription struct {
	ID            string
	ProjectID     string
	Endpoint      string
	KeysEncrypted []byte
	UserAgent     *string
	Status        string // active | gone
	LastUsedAt    *time.Time
	ExpiresAt     *time.Time
	// SenderID binds an FCM/APNs device subscription to its push
	// sender; nil is an instance WebPush (VAPID) subscription.
	SenderID  *string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// PushKeys is the plaintext inside PushSubscription.KeysEncrypted.
type PushKeys struct {
	P256DH string `json:"p256dh"`
	Auth   string `json:"auth"`
}

func (k PushKeys) Marshal() ([]byte, error) { return json.Marshal(k) }

func UnmarshalPushKeys(plain []byte) (PushKeys, error) {
	var k PushKeys
	if err := json.Unmarshal(plain, &k); err != nil {
		return PushKeys{}, fmt.Errorf("push subscription keys: %w", err)
	}
	return k, nil
}

// PushMessage is one queued push in the outbox.
type PushMessage struct {
	ID                string
	ProjectID         string
	SubscriptionID    *string
	SenderID          *string
	Title             string
	Body              string
	URL               *string
	Status            string // queued sending sent failed canceled
	Attempts          int
	NextAttemptAt     time.Time
	ProviderMessageID *string
	LastError         *string
	IdempotencyKey    *string
	IdempotencyHash   []byte
	ClaimedAt         *time.Time
	SentAt            *time.Time
	Metadata          json.RawMessage
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

const pushSubscriptionColumns = `id, project_id, endpoint, keys_encrypted, user_agent, status,
	last_used_at, expires_at, created_at, updated_at, sender_id`

func scanPushSubscription(row pgx.Row) (PushSubscription, error) {
	var s PushSubscription
	err := row.Scan(&s.ID, &s.ProjectID, &s.Endpoint, &s.KeysEncrypted, &s.UserAgent, &s.Status,
		&s.LastUsedAt, &s.ExpiresAt, &s.CreatedAt, &s.UpdatedAt, &s.SenderID)
	return s, err
}

const pushMessageColumns = `id, project_id, subscription_id, title, body, url, status, attempts,
	next_attempt_at, provider_message_id, last_error, idempotency_key, idempotency_hash,
	claimed_at, sent_at, metadata, created_at, updated_at, sender_id`

func scanPushMessage(row pgx.Row) (PushMessage, error) {
	var m PushMessage
	err := row.Scan(&m.ID, &m.ProjectID, &m.SubscriptionID, &m.Title, &m.Body, &m.URL, &m.Status, &m.Attempts,
		&m.NextAttemptAt, &m.ProviderMessageID, &m.LastError, &m.IdempotencyKey, &m.IdempotencyHash,
		&m.ClaimedAt, &m.SentAt, &m.Metadata, &m.CreatedAt, &m.UpdatedAt, &m.SenderID)
	if m.Metadata == nil {
		m.Metadata = json.RawMessage("{}")
	}
	return m, err
}

// UpsertPushSubscription inserts or refreshes the subscription for
// (project, endpoint): a re-subscribe (key rotation in the browser) updates
// the sealed keys/user_agent and revives a gone subscription in place,
// keeping the same id. created=false when an existing row was refreshed.
// The caller decides the HTTP status (201 new, 200 refreshed) and writes
// the audit event only for new rows — a refresh emits push_subscription.updated.
func (s *Store) UpsertPushSubscription(ctx context.Context, sub PushSubscription, actor EventActor) (PushSubscription, bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return PushSubscription{}, false, fmt.Errorf("begin upsert push subscription: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var existingID string
	err = tx.QueryRow(ctx, `SELECT id FROM push_subscriptions WHERE project_id = $1 AND endpoint = $2`, sub.ProjectID, sub.Endpoint).Scan(&existingID)
	created := errors.Is(err, pgx.ErrNoRows)
	if err != nil && !created {
		return PushSubscription{}, false, fmt.Errorf("read push subscription: %w", err)
	}
	var out PushSubscription
	if created {
		sub.ID = id.New("pushsub")
		out, err = scanPushSubscription(tx.QueryRow(ctx, `
			INSERT INTO push_subscriptions (id, project_id, endpoint, keys_encrypted, user_agent, sender_id)
			VALUES ($1,$2,$3,$4,$5,$6) RETURNING `+pushSubscriptionColumns,
			sub.ID, sub.ProjectID, sub.Endpoint, sub.KeysEncrypted, sub.UserAgent, sub.SenderID))
	} else {
		out, err = scanPushSubscription(tx.QueryRow(ctx, `
			UPDATE push_subscriptions SET keys_encrypted = $3, user_agent = $4, sender_id = $5, status = 'active',
				expires_at = NULL, updated_at = now()
			WHERE project_id = $1 AND endpoint = $2 RETURNING `+pushSubscriptionColumns,
			sub.ProjectID, sub.Endpoint, sub.KeysEncrypted, sub.UserAgent, sub.SenderID))
	}
	if err != nil {
		return PushSubscription{}, false, fmt.Errorf("upsert push subscription: %w", err)
	}
	typ := "push_subscription.created"
	if !created {
		typ = "push_subscription.updated"
	}
	if _, err := insertEventActorTx(ctx, tx, sub.ProjectID, typ, "push_subscription", out.ID, map[string]any{
		"endpoint_host": endpointHost(out.Endpoint), "status": out.Status,
	}, actor); err != nil {
		return PushSubscription{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return PushSubscription{}, false, fmt.Errorf("commit upsert push subscription: %w", err)
	}
	return out, created, nil
}

func endpointHost(endpoint string) string {
	// Avoid importing net/url cycles of concern: small parse by hand is fine
	// here because the API layer already validated the URL shape.
	for i := 0; i+2 < len(endpoint); i++ {
		if endpoint[i:i+3] == "://" {
			rest := endpoint[i+3:]
			for j, c := range rest {
				if c == '/' || c == '?' || c == '#' {
					return rest[:j]
				}
			}
			return rest
		}
	}
	return ""
}

func (s *Store) GetPushSubscription(ctx context.Context, projectID, subID string) (PushSubscription, error) {
	sub, err := scanPushSubscription(s.db.QueryRow(ctx, `SELECT `+pushSubscriptionColumns+` FROM push_subscriptions WHERE project_id = $1 AND id = $2`, projectID, subID))
	if errors.Is(err, pgx.ErrNoRows) {
		return PushSubscription{}, ErrNotFound
	}
	if err != nil {
		return PushSubscription{}, fmt.Errorf("read push subscription: %w", err)
	}
	return sub, nil
}

func (s *Store) ListPushSubscriptions(ctx context.Context, projectID, senderID, cursor string, limit int) ([]PushSubscription, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{projectID}
	where := "project_id = $1"
	if senderID != "" {
		args = append(args, senderID)
		where += fmt.Sprintf(" AND sender_id = $%d", len(args))
	}
	if cursor != "" {
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM push_subscriptions WHERE project_id = $1 AND id = $2)`, projectID, cursor).Scan(&exists); err != nil {
			return nil, "", err
		}
		if !exists {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, cursor)
		where += fmt.Sprintf(" AND id < $%d", len(args))
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(ctx, `SELECT `+pushSubscriptionColumns+` FROM push_subscriptions WHERE `+where+fmt.Sprintf(` ORDER BY id DESC LIMIT $%d`, len(args)), args...)
	if err != nil {
		return nil, "", fmt.Errorf("list push subscriptions: %w", err)
	}
	defer rows.Close()
	var out []PushSubscription
	for rows.Next() {
		sub, err := scanPushSubscription(rows)
		if err != nil {
			return nil, "", fmt.Errorf("scan push subscription: %w", err)
		}
		out = append(out, sub)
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

// DeletePushSubscription refuses while queued/sending messages reference
// the subscription (ErrPushInUse), mirroring SMS senders; terminal
// history keeps the row's id dangling via ON DELETE SET NULL.
func (s *Store) DeletePushSubscription(ctx context.Context, projectID, subID string, actor EventActor) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete push subscription: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var active int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM push_messages WHERE subscription_id = $1 AND status IN ('queued','sending')`, subID).Scan(&active); err != nil {
		return fmt.Errorf("count active push messages: %w", err)
	}
	if active > 0 {
		return ErrPushInUse
	}
	tag, err := tx.Exec(ctx, `DELETE FROM push_subscriptions WHERE project_id = $1 AND id = $2`, projectID, subID)
	if err != nil {
		return fmt.Errorf("delete push subscription: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "push_subscription.deleted", "push_subscription", subID, map[string]any{}, actor); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// --- messages ---

type CreatePushInput struct {
	ProjectID      string
	SubscriptionID string
	// SenderID is the client-supplied sender, when any; the stored
	// sender is always derived from the subscription and a mismatch
	// fails with ErrPushSenderMismatch.
	SenderID        *string
	Title           string
	Body            string
	URL             *string
	IdempotencyKey  string
	IdempotencyHash []byte
	Metadata        json.RawMessage
	Actor           EventActor
}

func (s *Store) pushByIdempotencyTx(ctx context.Context, tx pgx.Tx, projectID, key string, hash []byte) (PushMessage, bool, error) {
	m, err := scanPushMessage(tx.QueryRow(ctx, `SELECT `+pushMessageColumns+` FROM push_messages WHERE project_id = $1 AND idempotency_key = $2`, projectID, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return PushMessage{}, false, nil
	}
	if err != nil {
		return PushMessage{}, false, fmt.Errorf("read push idempotency key: %w", err)
	}
	if len(hash) > 0 && len(m.IdempotencyHash) > 0 && string(m.IdempotencyHash) != string(hash) {
		return PushMessage{}, false, ErrIdempotencyConflict
	}
	return m, true, nil
}

// FindIdempotentPush is the read-only pre-check (race covered again in the
// create transaction, mirroring SMS).
func (s *Store) FindIdempotentPush(ctx context.Context, projectID, key string, hash []byte) (PushMessage, bool, error) {
	if key == "" {
		return PushMessage{}, false, nil
	}
	m, err := scanPushMessage(s.db.QueryRow(ctx, `SELECT `+pushMessageColumns+` FROM push_messages WHERE project_id = $1 AND idempotency_key = $2`, projectID, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return PushMessage{}, false, nil
	}
	if err != nil {
		return PushMessage{}, false, fmt.Errorf("read push idempotency key: %w", err)
	}
	if len(hash) > 0 && len(m.IdempotencyHash) > 0 && string(m.IdempotencyHash) != string(hash) {
		return PushMessage{}, false, ErrIdempotencyConflict
	}
	return m, true, nil
}

func (s *Store) CreatePushMessage(ctx context.Context, in CreatePushInput) (PushMessage, bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return PushMessage{}, false, fmt.Errorf("begin create push message: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if in.IdempotencyKey != "" {
		existing, found, err := s.pushByIdempotencyTx(ctx, tx, in.ProjectID, in.IdempotencyKey, in.IdempotencyHash)
		if err != nil {
			return PushMessage{}, false, err
		}
		if found {
			return existing, true, nil
		}
	}
	// The subscription must exist in this project and not be known gone.
	// The message's sender is derived from the subscription's binding.
	var status string
	var subSender *string
	if err := tx.QueryRow(ctx, `SELECT status, sender_id FROM push_subscriptions WHERE project_id = $1 AND id = $2 FOR UPDATE`, in.ProjectID, in.SubscriptionID).Scan(&status, &subSender); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return PushMessage{}, false, ErrNotFound
		}
		return PushMessage{}, false, fmt.Errorf("read push subscription: %w", err)
	}
	if status == "gone" {
		return PushMessage{}, false, ErrPushGone
	}
	if in.SenderID != nil && *in.SenderID != "" {
		if subSender == nil || *subSender != *in.SenderID {
			return PushMessage{}, false, ErrPushSenderMismatch
		}
	}
	m := PushMessage{
		ID: id.New("push"), ProjectID: in.ProjectID, Title: in.Title, Body: in.Body, URL: in.URL,
		Status: "queued", NextAttemptAt: time.Now(), Metadata: in.Metadata, SenderID: subSender,
	}
	subID := in.SubscriptionID
	m.SubscriptionID = &subID
	if len(m.Metadata) == 0 {
		m.Metadata = json.RawMessage("{}")
	}
	var idemKey *string
	if in.IdempotencyKey != "" {
		idemKey = &in.IdempotencyKey
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO push_messages (id, project_id, subscription_id, title, body, url, status, next_attempt_at,
			idempotency_key, idempotency_hash, metadata, sender_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,now(),$8,$9,$10,$11)
		RETURNING created_at, updated_at`, m.ID, m.ProjectID, subID, m.Title, m.Body, in.URL, m.Status,
		idemKey, in.IdempotencyHash, string(m.Metadata), m.SenderID).Scan(&m.CreatedAt, &m.UpdatedAt)
	if isUniqueViolation(err) && idemKey != nil {
		_ = tx.Rollback(ctx)
		w, found, ferr := s.FindIdempotentPush(ctx, in.ProjectID, *idemKey, in.IdempotencyHash)
		if ferr != nil {
			return PushMessage{}, false, ferr
		}
		if found {
			return w, true, nil
		}
		return PushMessage{}, false, ErrIdempotencyConflict
	}
	if err != nil {
		return PushMessage{}, false, fmt.Errorf("create push message: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, in.ProjectID, "push.queued", "push_message", m.ID, map[string]any{
		"subscription_id": subID, "status": "queued",
	}, in.Actor); err != nil {
		return PushMessage{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return PushMessage{}, false, fmt.Errorf("commit create push message: %w", err)
	}
	m.IdempotencyKey = idemKey
	m.IdempotencyHash = in.IdempotencyHash
	return m, false, nil
}

func (s *Store) GetPushMessage(ctx context.Context, projectID, messageID string) (PushMessage, error) {
	m, err := scanPushMessage(s.db.QueryRow(ctx, `SELECT `+pushMessageColumns+` FROM push_messages WHERE project_id = $1 AND id = $2`, projectID, messageID))
	if errors.Is(err, pgx.ErrNoRows) {
		return PushMessage{}, ErrNotFound
	}
	if err != nil {
		return PushMessage{}, fmt.Errorf("read push message: %w", err)
	}
	return m, err
}

type PushFilter struct {
	Status         string
	SubscriptionID string
	SenderID       string
}

func (s *Store) ListPushMessages(ctx context.Context, projectID string, f PushFilter, cursor string, limit int) ([]PushMessage, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{projectID}
	where := "project_id = $1"
	if f.Status != "" {
		args = append(args, f.Status)
		where += fmt.Sprintf(" AND status = $%d", len(args))
	}
	if f.SubscriptionID != "" {
		args = append(args, f.SubscriptionID)
		where += fmt.Sprintf(" AND subscription_id = $%d", len(args))
	}
	if f.SenderID != "" {
		args = append(args, f.SenderID)
		where += fmt.Sprintf(" AND sender_id = $%d", len(args))
	}
	if cursor != "" {
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM push_messages WHERE project_id = $1 AND id = $2)`, projectID, cursor).Scan(&exists); err != nil {
			return nil, "", err
		}
		if !exists {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, cursor)
		where += fmt.Sprintf(" AND id < $%d", len(args))
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(ctx, `SELECT `+pushMessageColumns+` FROM push_messages WHERE `+where+fmt.Sprintf(` ORDER BY id DESC LIMIT $%d`, len(args)), args...)
	if err != nil {
		return nil, "", fmt.Errorf("list push messages: %w", err)
	}
	defer rows.Close()
	var out []PushMessage
	for rows.Next() {
		m, err := scanPushMessage(rows)
		if err != nil {
			return nil, "", fmt.Errorf("scan push message: %w", err)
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

// CancelPushMessage: only queued -> canceled (else ErrPushNotCancellable).
func (s *Store) CancelPushMessage(ctx context.Context, projectID, messageID string, actor EventActor) (PushMessage, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return PushMessage{}, fmt.Errorf("begin cancel push: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	m, err := scanPushMessage(tx.QueryRow(ctx, `SELECT `+pushMessageColumns+` FROM push_messages WHERE project_id = $1 AND id = $2 FOR UPDATE`, projectID, messageID))
	if errors.Is(err, pgx.ErrNoRows) {
		return PushMessage{}, ErrNotFound
	}
	if err != nil {
		return PushMessage{}, err
	}
	if m.Status != "queued" {
		return PushMessage{}, ErrPushNotCancellable
	}
	if _, err := tx.Exec(ctx, `UPDATE push_messages SET status = 'canceled', updated_at = now() WHERE id = $1`, m.ID); err != nil {
		return PushMessage{}, err
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "push.canceled", "push_message", m.ID, map[string]any{"detail": "Canceled by the API while queued"}, actor); err != nil {
		return PushMessage{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return PushMessage{}, fmt.Errorf("commit cancel push: %w", err)
	}
	m.Status = "canceled"
	return m, nil
}

// ReclaimExpiredPush returns sending messages whose lease expired to queued.
func (s *Store) ReclaimExpiredPush(ctx context.Context, lease time.Duration) (int64, error) {
	tag, err := s.db.Exec(ctx, `
		UPDATE push_messages SET status = 'queued', claimed_at = NULL, updated_at = now()
		WHERE status = 'sending' AND claimed_at < now() - $1::interval`, lease.String())
	if err != nil {
		return 0, fmt.Errorf("reclaim push: %w", err)
	}
	return tag.RowsAffected(), nil
}

// ClaimPushBatch claims queued messages whose subscription is active.
func (s *Store) ClaimPushBatch(ctx context.Context, limit int) ([]PushMessage, error) {
	if limit <= 0 {
		limit = 10
	}
	rows, err := s.db.Query(ctx, `
		UPDATE push_messages SET status = 'sending', claimed_at = now(), updated_at = now()
		WHERE id IN (
			SELECT m.id FROM push_messages m
			JOIN push_subscriptions sub ON sub.id = m.subscription_id
			WHERE m.status = 'queued' AND m.next_attempt_at <= now() AND sub.status = 'active'
			ORDER BY m.created_at, m.id
			FOR UPDATE OF m SKIP LOCKED
			LIMIT $1)
		RETURNING `+pushMessageColumns, limit)
	if err != nil {
		return nil, fmt.Errorf("claim push batch: %w", err)
	}
	defer rows.Close()
	var out []PushMessage
	for rows.Next() {
		m, err := scanPushMessage(rows)
		if err != nil {
			return nil, fmt.Errorf("scan claimed push: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// PushOutcome is one delivery attempt's recorded result.
type PushOutcome struct {
	MessageID         string
	Sent              bool
	Transient         bool
	Permanent         bool
	Gone              bool // push service answered 404/410: subscription dies with it
	ProviderMessageID string
	ErrorDetail       string
}

// RecordPushOutcome writes one attempt's outcome and its event in a tx.
// sent -> sent (+sent_at, subscription last_used_at); transient -> queued
// with backoff until PushRetryMaxAttempts, then failed; permanent -> failed;
// gone -> failed + subscription status gone (+push.subscription_gone event).
func (s *Store) RecordPushOutcome(ctx context.Context, oc PushOutcome) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin push outcome: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	m, err := scanPushMessage(tx.QueryRow(ctx, `SELECT `+pushMessageColumns+` FROM push_messages WHERE id = $1 FOR UPDATE`, oc.MessageID))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	attempts := m.Attempts + 1
	now := time.Now()
	status := "failed"
	typ := "push.failed"
	var nextAttempt *time.Time
	if oc.Sent {
		status, typ = "sent", "push.sent"
		nextAttempt = &now
	} else if oc.Transient && attempts < PushRetryMaxAttempts {
		status, typ = "queued", "push.failed"
		t := now.Add(PushBackoff(attempts))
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
		UPDATE push_messages SET status = $2, attempts = $3,
			next_attempt_at = COALESCE($4, next_attempt_at),
			provider_message_id = $5, last_error = $6, claimed_at = NULL,
			sent_at = COALESCE($7, sent_at), updated_at = now()
		WHERE id = $1 AND status = 'sending'`, m.ID, status, attempts, nextAttempt, providerID, lastErr, sentAt)
	if err != nil {
		return fmt.Errorf("record push outcome: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrPushNotCancellable
	}
	if oc.Sent && m.SubscriptionID != nil {
		if _, err := tx.Exec(ctx, `UPDATE push_subscriptions SET last_used_at = now() WHERE id = $1`, *m.SubscriptionID); err != nil {
			return fmt.Errorf("stamp push subscription: %w", err)
		}
	}
	if oc.Gone && m.SubscriptionID != nil {
		if _, err := tx.Exec(ctx, `UPDATE push_subscriptions SET status = 'gone', expires_at = now(), updated_at = now() WHERE id = $1`, *m.SubscriptionID); err != nil {
			return fmt.Errorf("expire push subscription: %w", err)
		}
		// Other queued messages to this subscription can never deliver:
		// fail them now instead of leaving them queued forever.
		if _, err := tx.Exec(ctx, `UPDATE push_messages SET status = 'failed', claimed_at = NULL,
			last_error = 'push subscription is gone', updated_at = now()
			WHERE subscription_id = $1 AND status = 'queued'`, *m.SubscriptionID); err != nil {
			return fmt.Errorf("fail queued push to gone subscription: %w", err)
		}
	}
	data := map[string]any{"attempts": attempts, "status": status}
	if m.SubscriptionID != nil {
		data["subscription_id"] = *m.SubscriptionID
	}
	if oc.ErrorDetail != "" {
		data["error"] = oc.ErrorDetail
	}
	if oc.ProviderMessageID != "" {
		data["provider_message_id"] = oc.ProviderMessageID
	}
	if _, err := insertEventTx(ctx, tx, m.ProjectID, typ, "push_message", m.ID, data); err != nil {
		return err
	}
	if oc.Gone && m.SubscriptionID != nil {
		if _, err := insertEventTx(ctx, tx, m.ProjectID, "push.subscription_gone", "push_subscription", *m.SubscriptionID, map[string]any{
			"message_id": m.ID, "error": oc.ErrorDetail,
		}); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
