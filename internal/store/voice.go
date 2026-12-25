package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
)

// ErrVoiceCallNotCancelable signals a cancel attempt after dialing has started.
var ErrVoiceCallNotCancelable = errors.New("voice call cannot be canceled in its current status")

// VoiceSender is a configured programmable voice transport row.
type VoiceSender struct {
	ID                   string
	ProjectID            string
	Kind                 string
	Name                 string
	Enabled              bool
	FromNumber           string
	CredentialsEncrypted []byte
	ConfigJSON           json.RawMessage
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

// VoiceCall is one outbound programmable voice call row.
type VoiceCall struct {
	ID              string
	ProjectID       string
	SenderID        *string
	ToNumber        string
	FromNumber      string
	TTSText         *string
	TTSVoice        *string
	TTSLanguage     *string
	AudioURL        *string
	Record          bool
	Status          string
	Attempts        int
	NextAttemptAt   time.Time
	ScheduledAt     *time.Time
	ProviderCallID  *string
	DurationSeconds *int
	RecordingURL    *string
	LastError       *string
	ClaimedAt       *time.Time
	StartedAt       *time.Time
	AnsweredAt      *time.Time
	EndedAt         *time.Time
	Metadata        json.RawMessage
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// VoiceInboundCall is one received inbound call webhook record.
type VoiceInboundCall struct {
	ID              string
	ProjectID       string
	SenderID        *string
	FromNumber      string
	ToNumber        string
	ProviderCallID  *string
	Status          string
	DurationSeconds *int
	RecordingURL    *string
	Digits          *string
	RawPayload      json.RawMessage
	CreatedAt       time.Time
}

const voiceSenderCols = `id, project_id, kind, name, enabled, from_number, credentials_encrypted, config_json, created_at, updated_at`
const voiceCallCols = `id, project_id, sender_id, to_number, from_number, tts_text, tts_voice, tts_language, audio_url, record, status, attempts, next_attempt_at, scheduled_at, provider_call_id, duration_seconds, recording_url, last_error, claimed_at, started_at, answered_at, ended_at, metadata, created_at, updated_at`
const voiceInboundCols = `id, project_id, sender_id, from_number, to_number, provider_call_id, status, duration_seconds, recording_url, digits, raw_payload, created_at`

func scanVoiceSender(row pgx.Row) (VoiceSender, error) {
	var s VoiceSender
	var cfg []byte
	err := row.Scan(
		&s.ID, &s.ProjectID, &s.Kind, &s.Name, &s.Enabled, &s.FromNumber,
		&s.CredentialsEncrypted, &cfg, &s.CreatedAt, &s.UpdatedAt,
	)
	if len(cfg) == 0 {
		s.ConfigJSON = json.RawMessage("{}")
	} else {
		s.ConfigJSON = json.RawMessage(cfg)
	}
	return s, err
}

func scanVoiceCall(row pgx.Row) (VoiceCall, error) {
	var c VoiceCall
	var meta []byte
	err := row.Scan(
		&c.ID, &c.ProjectID, &c.SenderID, &c.ToNumber, &c.FromNumber,
		&c.TTSText, &c.TTSVoice, &c.TTSLanguage, &c.AudioURL, &c.Record,
		&c.Status, &c.Attempts, &c.NextAttemptAt, &c.ScheduledAt,
		&c.ProviderCallID, &c.DurationSeconds, &c.RecordingURL, &c.LastError,
		&c.ClaimedAt, &c.StartedAt, &c.AnsweredAt, &c.EndedAt, &meta,
		&c.CreatedAt, &c.UpdatedAt,
	)
	if len(meta) == 0 {
		c.Metadata = json.RawMessage("{}")
	} else {
		c.Metadata = json.RawMessage(meta)
	}
	return c, err
}

func scanVoiceInbound(row pgx.Row) (VoiceInboundCall, error) {
	var c VoiceInboundCall
	var raw []byte
	err := row.Scan(
		&c.ID, &c.ProjectID, &c.SenderID, &c.FromNumber, &c.ToNumber,
		&c.ProviderCallID, &c.Status, &c.DurationSeconds, &c.RecordingURL,
		&c.Digits, &raw, &c.CreatedAt,
	)
	if len(raw) == 0 {
		c.RawPayload = json.RawMessage("{}")
	} else {
		c.RawPayload = json.RawMessage(raw)
	}
	return c, err
}

func (s *Store) CreateVoiceSender(ctx context.Context, snd VoiceSender, actor EventActor) (VoiceSender, error) {
	cfg := snd.ConfigJSON
	if len(cfg) == 0 {
		cfg = json.RawMessage("{}")
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return VoiceSender{}, fmt.Errorf("begin create voice sender: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	sid := id.New("vcs")
	out, err := scanVoiceSender(tx.QueryRow(ctx, `
		INSERT INTO voice_senders (id, project_id, kind, name, enabled, from_number, credentials_encrypted, config_json)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING `+voiceSenderCols,
		sid, snd.ProjectID, snd.Kind, snd.Name, snd.Enabled, snd.FromNumber, snd.CredentialsEncrypted, []byte(cfg),
	))
	if err != nil {
		return VoiceSender{}, fmt.Errorf("insert voice sender: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, out.ProjectID, "voice_sender.created", "voice_sender", out.ID, map[string]any{"kind": out.Kind, "name": out.Name}, actor); err != nil {
		return VoiceSender{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return VoiceSender{}, fmt.Errorf("commit create voice sender: %w", err)
	}
	return out, nil
}

func (s *Store) ListVoiceSenders(ctx context.Context, projectID string) ([]VoiceSender, error) {
	rows, err := s.db.Query(ctx, `
		SELECT `+voiceSenderCols+` FROM voice_senders
		WHERE project_id = $1 ORDER BY created_at, id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list voice senders: %w", err)
	}
	defer rows.Close()
	out := make([]VoiceSender, 0)
	for rows.Next() {
		snd, err := scanVoiceSender(rows)
		if err != nil {
			return nil, fmt.Errorf("scan voice sender: %w", err)
		}
		out = append(out, snd)
	}
	return out, rows.Err()
}

func (s *Store) GetVoiceSender(ctx context.Context, projectID, senderID string) (VoiceSender, error) {
	snd, err := scanVoiceSender(s.db.QueryRow(ctx, `
		SELECT `+voiceSenderCols+` FROM voice_senders
		WHERE project_id = $1 AND id = $2`, projectID, senderID))
	if errors.Is(err, pgx.ErrNoRows) {
		return VoiceSender{}, ErrNotFound
	}
	if err != nil {
		return VoiceSender{}, fmt.Errorf("get voice sender: %w", err)
	}
	return snd, nil
}

func (s *Store) VoiceSenderByID(ctx context.Context, senderID string) (VoiceSender, error) {
	snd, err := scanVoiceSender(s.db.QueryRow(ctx, `
		SELECT `+voiceSenderCols+` FROM voice_senders WHERE id = $1`, senderID))
	if errors.Is(err, pgx.ErrNoRows) {
		return VoiceSender{}, ErrNotFound
	}
	if err != nil {
		return VoiceSender{}, fmt.Errorf("lookup voice sender by id: %w", err)
	}
	return snd, nil
}

func (s *Store) FirstEnabledVoiceSender(ctx context.Context, projectID string) (VoiceSender, error) {
	snd, err := scanVoiceSender(s.db.QueryRow(ctx, `
		SELECT `+voiceSenderCols+` FROM voice_senders
		WHERE project_id = $1 AND enabled = true
		ORDER BY created_at, id LIMIT 1`, projectID))
	if errors.Is(err, pgx.ErrNoRows) {
		return VoiceSender{}, ErrNotFound
	}
	if err != nil {
		return VoiceSender{}, fmt.Errorf("first enabled voice sender: %w", err)
	}
	return snd, nil
}

type UpdateVoiceSenderInput struct {
	Name                 *string
	Enabled              *bool
	FromNumber           *string
	CredentialsEncrypted []byte // non-nil replaces encrypted blob
	ConfigJSON           json.RawMessage
}

func (s *Store) UpdateVoiceSender(ctx context.Context, projectID, senderID string, in UpdateVoiceSenderInput, actor EventActor) (VoiceSender, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return VoiceSender{}, fmt.Errorf("begin update voice sender: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	cur, err := scanVoiceSender(tx.QueryRow(ctx, `
		SELECT `+voiceSenderCols+` FROM voice_senders
		WHERE project_id = $1 AND id = $2 FOR UPDATE`, projectID, senderID))
	if errors.Is(err, pgx.ErrNoRows) {
		return VoiceSender{}, ErrNotFound
	}
	if err != nil {
		return VoiceSender{}, fmt.Errorf("lock voice sender: %w", err)
	}
	if in.Name != nil {
		cur.Name = *in.Name
	}
	if in.Enabled != nil {
		cur.Enabled = *in.Enabled
	}
	if in.FromNumber != nil {
		cur.FromNumber = *in.FromNumber
	}
	if in.CredentialsEncrypted != nil {
		cur.CredentialsEncrypted = in.CredentialsEncrypted
	}
	if len(in.ConfigJSON) > 0 {
		cur.ConfigJSON = in.ConfigJSON
	}
	out, err := scanVoiceSender(tx.QueryRow(ctx, `
		UPDATE voice_senders
		SET name = $3, enabled = $4, from_number = $5, credentials_encrypted = $6, config_json = $7, updated_at = now()
		WHERE project_id = $1 AND id = $2
		RETURNING `+voiceSenderCols,
		projectID, senderID, cur.Name, cur.Enabled, cur.FromNumber, cur.CredentialsEncrypted, []byte(cur.ConfigJSON),
	))
	if err != nil {
		return VoiceSender{}, fmt.Errorf("update voice sender: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "voice_sender.updated", "voice_sender", out.ID, map[string]any{"kind": out.Kind, "name": out.Name, "enabled": out.Enabled}, actor); err != nil {
		return VoiceSender{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return VoiceSender{}, fmt.Errorf("commit update voice sender: %w", err)
	}
	return out, nil
}

func (s *Store) DeleteVoiceSender(ctx context.Context, projectID, senderID string, actor EventActor) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete voice sender: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var kind, name string
	err = tx.QueryRow(ctx, `DELETE FROM voice_senders WHERE project_id = $1 AND id = $2 RETURNING kind, name`, projectID, senderID).Scan(&kind, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("delete voice sender: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "voice_sender.deleted", "voice_sender", senderID, map[string]any{"kind": kind, "name": name}, actor); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type CreateVoiceCallInput struct {
	ProjectID      string
	SenderID       *string
	ToNumber       string
	FromNumber     string
	TTSText        *string
	TTSVoice       *string
	TTSLanguage    *string
	AudioURL       *string
	Record         bool
	ScheduledAt    *time.Time
	Suppressed     bool
	IdempotencyKey string
	Metadata       json.RawMessage
	Actor          EventActor
}

func (s *Store) CreateVoiceCall(ctx context.Context, in CreateVoiceCallInput) (VoiceCall, bool, error) {
	meta := in.Metadata
	if len(meta) == 0 {
		meta = json.RawMessage("{}")
	}
	var idemKey *string
	var idemHash []byte
	if in.IdempotencyKey != "" {
		k := in.IdempotencyKey
		idemKey = &k
		raw, _ := json.Marshal(map[string]any{
			"sender_id": in.SenderID, "to": in.ToNumber, "from": in.FromNumber,
			"tts_text": in.TTSText, "audio_url": in.AudioURL, "record": in.Record,
		})
		sum := sha256.Sum256(raw)
		idemHash = sum[:]
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return VoiceCall{}, false, fmt.Errorf("begin create voice call: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if idemKey != nil {
		var existingHash []byte
		existing, gerr := scanVoiceCall(tx.QueryRow(ctx, `
			SELECT `+voiceCallCols+` FROM voice_calls
			WHERE project_id = $1 AND idempotency_key = $2`, in.ProjectID, *idemKey))
		if gerr == nil {
			_ = tx.QueryRow(ctx, `SELECT idempotency_hash FROM voice_calls WHERE id = $1`, existing.ID).Scan(&existingHash)
			if len(existingHash) > 0 && string(existingHash) != string(idemHash) {
				return VoiceCall{}, false, ErrIdempotencyConflict
			}
			return existing, true, tx.Commit(ctx)
		}
		if !errors.Is(gerr, pgx.ErrNoRows) {
			return VoiceCall{}, false, fmt.Errorf("lookup voice idempotency: %w", gerr)
		}
	}

	status := "queued"
	nextAttempt := time.Now()
	if in.Suppressed {
		status = "suppressed"
	} else if in.ScheduledAt != nil && in.ScheduledAt.After(nextAttempt) {
		status = "scheduled"
		nextAttempt = *in.ScheduledAt
	}

	vid := id.New("vc")
	call, err := scanVoiceCall(tx.QueryRow(ctx, `
		INSERT INTO voice_calls (id, project_id, sender_id, to_number, from_number, tts_text, tts_voice, tts_language, audio_url, record, status, next_attempt_at, scheduled_at, idempotency_key, idempotency_hash, metadata)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
		RETURNING `+voiceCallCols,
		vid, in.ProjectID, in.SenderID, in.ToNumber, in.FromNumber,
		in.TTSText, in.TTSVoice, in.TTSLanguage, in.AudioURL, in.Record,
		status, nextAttempt, in.ScheduledAt, idemKey, idemHash, []byte(meta),
	))
	if err != nil {
		return VoiceCall{}, false, fmt.Errorf("insert voice call: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, call.ProjectID, "voice."+status, "voice_call", call.ID, map[string]any{"to": call.ToNumber, "from": call.FromNumber}, in.Actor); err != nil {
		return VoiceCall{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return VoiceCall{}, false, fmt.Errorf("commit create voice call: %w", err)
	}
	return call, false, nil
}

func (s *Store) GetVoiceCall(ctx context.Context, projectID, callID string) (VoiceCall, error) {
	c, err := scanVoiceCall(s.db.QueryRow(ctx, `
		SELECT `+voiceCallCols+` FROM voice_calls
		WHERE project_id = $1 AND id = $2`, projectID, callID))
	if errors.Is(err, pgx.ErrNoRows) {
		return VoiceCall{}, ErrNotFound
	}
	if err != nil {
		return VoiceCall{}, fmt.Errorf("get voice call: %w", err)
	}
	return c, nil
}

type VoiceCallFilter struct {
	Status   string
	SenderID string
	To       string
}

func (s *Store) ListVoiceCalls(ctx context.Context, projectID string, f VoiceCallFilter, cursor string, limit int) ([]VoiceCall, string, error) {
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
	if cursor != "" {
		var cAt time.Time
		if err := s.db.QueryRow(ctx, `SELECT created_at FROM voice_calls WHERE project_id = $1 AND id = $2`, projectID, cursor).Scan(&cAt); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, "", ErrInvalidCursor
			}
			return nil, "", err
		}
		args = append(args, cAt, cursor)
		where += fmt.Sprintf(" AND (created_at, id) < ($%d, $%d)", len(args)-1, len(args))
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(ctx, `
		SELECT `+voiceCallCols+` FROM voice_calls
		WHERE `+where+` ORDER BY created_at DESC, id DESC LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, "", fmt.Errorf("list voice calls: %w", err)
	}
	defer rows.Close()
	out := make([]VoiceCall, 0, min(limit, 32))
	for rows.Next() {
		c, err := scanVoiceCall(rows)
		if err != nil {
			return nil, "", err
		}
		out = append(out, c)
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

func (s *Store) CancelVoiceCall(ctx context.Context, projectID, callID string, actor EventActor) (VoiceCall, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return VoiceCall{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	cur, err := scanVoiceCall(tx.QueryRow(ctx, `
		SELECT `+voiceCallCols+` FROM voice_calls
		WHERE project_id = $1 AND id = $2 FOR UPDATE`, projectID, callID))
	if errors.Is(err, pgx.ErrNoRows) {
		return VoiceCall{}, ErrNotFound
	}
	if err != nil {
		return VoiceCall{}, err
	}
	if cur.Status != "queued" && cur.Status != "scheduled" {
		return VoiceCall{}, ErrVoiceCallNotCancelable
	}
	out, err := scanVoiceCall(tx.QueryRow(ctx, `
		UPDATE voice_calls SET status = 'canceled', updated_at = now()
		WHERE id = $1 RETURNING `+voiceCallCols, cur.ID))
	if err != nil {
		return VoiceCall{}, err
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "voice.canceled", "voice_call", out.ID, map[string]any{"to": out.ToNumber}, actor); err != nil {
		return VoiceCall{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return VoiceCall{}, err
	}
	return out, nil
}

func (s *Store) ReclaimExpiredVoiceCalls(ctx context.Context, lease time.Duration) (int64, error) {
	tag, err := s.db.Exec(ctx, `
		UPDATE voice_calls
		SET status = 'queued', claimed_at = NULL, next_attempt_at = now(), updated_at = now()
		WHERE status = 'dialing' AND claimed_at IS NOT NULL AND claimed_at < $1 AND provider_call_id IS NULL`,
		time.Now().Add(-lease))
	return tag.RowsAffected(), err
}

func (s *Store) PromoteDueScheduledVoiceCalls(ctx context.Context) (int64, error) {
	tag, err := s.db.Exec(ctx, `
		UPDATE voice_calls
		SET status = 'queued', next_attempt_at = now(), updated_at = now()
		WHERE status = 'scheduled' AND scheduled_at IS NOT NULL AND scheduled_at <= now()`)
	return tag.RowsAffected(), err
}

func (s *Store) ClaimVoiceCallBatch(ctx context.Context, limit int) ([]VoiceCall, error) {
	if limit <= 0 {
		limit = 10
	}
	rows, err := s.db.Query(ctx, `
		WITH picked AS (
			SELECT id FROM voice_calls
			WHERE status = 'queued' AND next_attempt_at <= now()
			ORDER BY next_attempt_at, created_at, id
			FOR UPDATE SKIP LOCKED
			LIMIT $1
		)
		UPDATE voice_calls v
		SET status = 'dialing', claimed_at = now(), attempts = v.attempts + 1, updated_at = now()
		FROM picked WHERE v.id = picked.id
		RETURNING v.id, v.project_id, v.sender_id, v.to_number, v.from_number, v.tts_text, v.tts_voice, v.tts_language, v.audio_url, v.record, v.status, v.attempts, v.next_attempt_at, v.scheduled_at, v.provider_call_id, v.duration_seconds, v.recording_url, v.last_error, v.claimed_at, v.started_at, v.answered_at, v.ended_at, v.metadata, v.created_at, v.updated_at`, limit)
	if err != nil {
		return nil, fmt.Errorf("claim voice batch: %w", err)
	}
	defer rows.Close()
	var out []VoiceCall
	for rows.Next() {
		c, err := scanVoiceCall(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) MarkVoiceCallDialed(ctx context.Context, callID, providerCallID, status string) error {
	if status == "" {
		status = "dialing"
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var projectID, to string
	err = tx.QueryRow(ctx, `
		UPDATE voice_calls
		SET provider_call_id = $2, status = $3, started_at = COALESCE(started_at, now()), claimed_at = NULL, updated_at = now()
		WHERE id = $1
		RETURNING project_id, to_number`, callID, providerCallID, status).Scan(&projectID, &to)
	if err != nil {
		return err
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "voice."+status, "voice_call", callID, map[string]any{"to": to, "provider_call_id": providerCallID}, EventActor{}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) MarkVoiceCallSuppressed(ctx context.Context, callID string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var projectID, to string
	err = tx.QueryRow(ctx, `
		UPDATE voice_calls
		SET status = 'suppressed', claimed_at = NULL, ended_at = now(), updated_at = now()
		WHERE id = $1
		RETURNING project_id, to_number`, callID).Scan(&projectID, &to)
	if err != nil {
		return err
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "voice.suppressed", "voice_call", callID, map[string]any{"to": to}, EventActor{}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) MarkVoiceCallRetry(ctx context.Context, callID, detail string, delay time.Duration) error {
	_, err := s.db.Exec(ctx, `
		UPDATE voice_calls
		SET status = 'queued', claimed_at = NULL, last_error = $2, next_attempt_at = $3, updated_at = now()
		WHERE id = $1`, callID, detail, time.Now().Add(delay))
	return err
}

func (s *Store) MarkVoiceCallFailed(ctx context.Context, callID, detail string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var projectID, to string
	err = tx.QueryRow(ctx, `
		UPDATE voice_calls
		SET status = 'failed', claimed_at = NULL, last_error = $2, ended_at = now(), updated_at = now()
		WHERE id = $1
		RETURNING project_id, to_number`, callID, detail).Scan(&projectID, &to)
	if err != nil {
		return err
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "voice.failed", "voice_call", callID, map[string]any{"to": to, "detail": detail}, EventActor{}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type VoiceStatusUpdate struct {
	SenderID        string
	ProviderCallID  string
	Status          string
	DurationSeconds *int
	RecordingURL    *string
}

// ApplyVoiceCallStatus updates an outbound call matched by (sender_id, provider_call_id).
// Returns (found, error).
func (s *Store) ApplyVoiceCallStatus(ctx context.Context, u VoiceStatusUpdate) (bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var callID, projectID, to string
	err = tx.QueryRow(ctx, `
		UPDATE voice_calls
		SET status = $3,
		    duration_seconds = COALESCE($4, duration_seconds),
		    recording_url = COALESCE($5, recording_url),
		    started_at = CASE WHEN $3 IN ('dialing','ringing','in_progress','completed') THEN COALESCE(started_at, now()) ELSE started_at END,
		    answered_at = CASE WHEN $3 IN ('in_progress','completed') THEN COALESCE(answered_at, now()) ELSE answered_at END,
		    ended_at = CASE WHEN $3 IN ('completed','busy','no_answer','failed','canceled') THEN COALESCE(ended_at, now()) ELSE ended_at END,
		    updated_at = now()
		WHERE sender_id = $1 AND provider_call_id = $2
		RETURNING id, project_id, to_number`,
		u.SenderID, u.ProviderCallID, u.Status, u.DurationSeconds, u.RecordingURL,
	).Scan(&callID, &projectID, &to)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, tx.Commit(ctx)
	}
	if err != nil {
		return false, err
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "voice."+u.Status, "voice_call", callID, map[string]any{"to": to, "provider_call_id": u.ProviderCallID}, EventActor{}); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func (s *Store) CreateVoiceInboundCall(ctx context.Context, in VoiceInboundCall) (VoiceInboundCall, error) {
	raw := in.RawPayload
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return VoiceInboundCall{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	vid := id.New("vcin")
	out, err := scanVoiceInbound(tx.QueryRow(ctx, `
		INSERT INTO voice_inbound_calls (id, project_id, sender_id, from_number, to_number, provider_call_id, status, duration_seconds, recording_url, digits, raw_payload)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (sender_id, provider_call_id) WHERE provider_call_id IS NOT NULL
		DO UPDATE SET status = EXCLUDED.status,
		              duration_seconds = COALESCE(EXCLUDED.duration_seconds, voice_inbound_calls.duration_seconds),
		              recording_url = COALESCE(EXCLUDED.recording_url, voice_inbound_calls.recording_url),
		              digits = COALESCE(EXCLUDED.digits, voice_inbound_calls.digits)
		RETURNING `+voiceInboundCols,
		vid, in.ProjectID, in.SenderID, in.FromNumber, in.ToNumber, in.ProviderCallID,
		in.Status, in.DurationSeconds, in.RecordingURL, in.Digits, []byte(raw),
	))
	if err != nil {
		return VoiceInboundCall{}, err
	}
	if _, err := insertEventActorTx(ctx, tx, out.ProjectID, "voice.inbound", "voice_inbound", out.ID, map[string]any{"from": out.FromNumber, "to": out.ToNumber, "status": out.Status}, EventActor{}); err != nil {
		return VoiceInboundCall{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return VoiceInboundCall{}, err
	}
	return out, nil
}

func (s *Store) ListVoiceInboundCalls(ctx context.Context, projectID, senderID, fromNumber, cursor string, limit int) ([]VoiceInboundCall, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{projectID}
	where := "project_id = $1"
	if senderID != "" {
		args = append(args, senderID)
		where += fmt.Sprintf(" AND sender_id = $%d", len(args))
	}
	if fromNumber != "" {
		args = append(args, fromNumber)
		where += fmt.Sprintf(" AND from_number = $%d", len(args))
	}
	if cursor != "" {
		var cAt time.Time
		if err := s.db.QueryRow(ctx, `SELECT created_at FROM voice_inbound_calls WHERE project_id = $1 AND id = $2`, projectID, cursor).Scan(&cAt); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, "", ErrInvalidCursor
			}
			return nil, "", err
		}
		args = append(args, cAt, cursor)
		where += fmt.Sprintf(" AND (created_at, id) < ($%d, $%d)", len(args)-1, len(args))
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(ctx, `
		SELECT `+voiceInboundCols+` FROM voice_inbound_calls
		WHERE `+where+` ORDER BY created_at DESC, id DESC LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	out := make([]VoiceInboundCall, 0, min(limit, 32))
	for rows.Next() {
		c, err := scanVoiceInbound(rows)
		if err != nil {
			return nil, "", err
		}
		out = append(out, c)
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

func (s *Store) GetVoiceInboundCall(ctx context.Context, projectID, callID string) (VoiceInboundCall, error) {
	c, err := scanVoiceInbound(s.db.QueryRow(ctx, `
		SELECT `+voiceInboundCols+` FROM voice_inbound_calls
		WHERE project_id = $1 AND id = $2`, projectID, callID))
	if errors.Is(err, pgx.ErrNoRows) {
		return VoiceInboundCall{}, ErrNotFound
	}
	if err != nil {
		return VoiceInboundCall{}, err
	}
	return c, nil
}
