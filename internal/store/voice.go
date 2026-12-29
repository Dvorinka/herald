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

// ErrVoiceCallTestMode signals a worker attempted to dial a test-mode row.
var ErrVoiceCallTestMode = errors.New("voice call is in test mode and cannot be dialed")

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
	Mode            string // "live" (default) or "test"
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
const voiceCallCols = `id, project_id, mode, sender_id, to_number, from_number, tts_text, tts_voice, tts_language, audio_url, record, status, attempts, next_attempt_at, scheduled_at, provider_call_id, duration_seconds, recording_url, last_error, claimed_at, started_at, answered_at, ended_at, metadata, created_at, updated_at`
const voiceInboundCols = `id, project_id, sender_id, from_number, to_number, provider_call_id, status, duration_seconds, recording_url, digits, raw_payload, created_at`

func voiceMode(mode string) string {
	if mode == "test" {
		return "test"
	}
	return "live"
}

// Voice status ranks implement the forward-only state machine: callbacks
// may move a call forward (dialing -> ringing -> in_progress -> terminal)
// but a late or out-of-order event never regresses a more advanced status.
var voiceStatusRank = map[string]int{
	"queued":      1,
	"scheduled":   1,
	"dialing":     2,
	"ringing":     3,
	"in_progress": 4,
	"completed":   10,
	"busy":        10,
	"no_answer":   10,
	"failed":      10,
	"canceled":    10,
	"suppressed":  10,
	"test":        10,
}

func voiceTerminal(status string) bool {
	return voiceStatusRank[status] >= 10
}

// VoiceStatusKnown reports whether status is a mapped call status (excludes
// test, which only the accept path may write).
func VoiceStatusKnown(status string) bool {
	_, ok := voiceStatusRank[status]
	return ok && status != "test"
}

func advanceVoiceStatus(cur, next string) string {
	if !VoiceStatusKnown(next) {
		return cur
	}
	if voiceTerminal(cur) {
		return cur
	}
	if voiceStatusRank[next] > voiceStatusRank[cur] {
		return next
	}
	return cur
}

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
		&c.ID, &c.ProjectID, &c.Mode, &c.SenderID, &c.ToNumber, &c.FromNumber,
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
	Mode           string // "live" (default) or "test"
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
	// DailyCap bounds how many live calls a project may create per UTC
	// day; zero disables the cap. Checked transactionally after the
	// idempotency replay lookup.
	DailyCap int
}

// ErrVoiceDailyLimit signals HERALD_VOICE_DAILY_CAP was reached for a project.
var ErrVoiceDailyLimit = errors.New("voice daily cap reached")

// CountVoiceCallsDialedSince counts outbound live calls that started at or
// after since, the worker-side budget check before another dial.
func (s *Store) CountVoiceCallsDialedSince(ctx context.Context, projectID string, since time.Time) (int, error) {
	var n int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM voice_calls WHERE project_id = $1 AND mode = 'live' AND started_at >= $2`, projectID, since).Scan(&n); err != nil {
		return 0, fmt.Errorf("count voice calls dialed: %w", err)
	}
	return n, nil
}

func normalizeVoiceMetadata(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return json.RawMessage("{}"), nil
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, errors.New("metadata must be a JSON object")
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

func voiceCallIdempotencyHash(in CreateVoiceCallInput, mode string, meta json.RawMessage) []byte {
	var sched any
	if in.ScheduledAt != nil {
		t := in.ScheduledAt.UTC()
		sched = t.Format(time.RFC3339Nano)
	}
	raw, _ := json.Marshal(map[string]any{
		"mode":         mode,
		"sender_id":    in.SenderID,
		"to":           in.ToNumber,
		"from":         in.FromNumber,
		"tts_text":     in.TTSText,
		"tts_voice":    in.TTSVoice,
		"tts_language": in.TTSLanguage,
		"audio_url":    in.AudioURL,
		"record":       in.Record,
		"scheduled_at": sched,
		"metadata":     json.RawMessage(meta),
	})
	sum := sha256.Sum256(raw)
	return sum[:]
}

func (s *Store) CreateVoiceCall(ctx context.Context, in CreateVoiceCallInput) (VoiceCall, bool, error) {
	mode := voiceMode(in.Mode)
	meta, err := normalizeVoiceMetadata(in.Metadata)
	if err != nil {
		return VoiceCall{}, false, err
	}
	var idemKey *string
	var idemHash []byte
	if in.IdempotencyKey != "" {
		k := in.IdempotencyKey
		idemKey = &k
		idemHash = voiceCallIdempotencyHash(in, mode, meta)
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
			WHERE project_id = $1 AND mode = $2 AND idempotency_key = $3`, in.ProjectID, mode, *idemKey))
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
	dailyCap, err := dailyCapTx(ctx, tx, in.ProjectID, "voice_daily_limit", in.DailyCap)
	if err != nil {
		return VoiceCall{}, false, err
	}
	if dailyCap > 0 && mode == "live" {
		dayStart := time.Now().UTC().Truncate(24 * time.Hour)
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "voice_daily|"+in.ProjectID+"|"+dayStart.Format("2006-01-02")); err != nil {
			return VoiceCall{}, false, fmt.Errorf("lock voice daily cap: %w", err)
		}
		var today int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM voice_calls WHERE project_id = $1 AND mode = 'live' AND created_at >= $2`, in.ProjectID, dayStart).Scan(&today); err != nil {
			return VoiceCall{}, false, fmt.Errorf("count voice daily cap: %w", err)
		}
		if today >= dailyCap {
			return VoiceCall{}, false, ErrVoiceDailyLimit
		}
	}

	now := time.Now()
	status := "queued"
	nextAttempt := now
	if mode == "test" {
		status = "test"
		if in.Suppressed {
			status = "suppressed"
		}
	} else if in.Suppressed {
		status = "suppressed"
	} else if in.ScheduledAt != nil && in.ScheduledAt.After(now) {
		status = "scheduled"
		nextAttempt = *in.ScheduledAt
	}

	vid := id.New("vc")
	call, err := scanVoiceCall(tx.QueryRow(ctx, `
		INSERT INTO voice_calls (id, project_id, mode, sender_id, to_number, from_number, tts_text, tts_voice, tts_language, audio_url, record, status, next_attempt_at, scheduled_at, idempotency_key, idempotency_hash, metadata)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
		RETURNING `+voiceCallCols,
		vid, in.ProjectID, mode, in.SenderID, in.ToNumber, in.FromNumber,
		in.TTSText, in.TTSVoice, in.TTSLanguage, in.AudioURL, in.Record,
		status, nextAttempt, in.ScheduledAt, idemKey, idemHash, []byte(meta),
	))
	if err != nil {
		if idemKey != nil && isUniqueViolation(err) {
			_ = tx.Rollback(ctx)
			existing, gerr := scanVoiceCall(s.db.QueryRow(ctx, `
				SELECT `+voiceCallCols+` FROM voice_calls
				WHERE project_id = $1 AND mode = $2 AND idempotency_key = $3`, in.ProjectID, mode, *idemKey))
			if gerr != nil {
				return VoiceCall{}, false, fmt.Errorf("read racing voice idempotency: %w", gerr)
			}
			var existingHash []byte
			_ = s.db.QueryRow(ctx, `SELECT idempotency_hash FROM voice_calls WHERE id = $1`, existing.ID).Scan(&existingHash)
			if len(existingHash) > 0 && string(existingHash) != string(idemHash) {
				return VoiceCall{}, false, ErrIdempotencyConflict
			}
			return existing, true, nil
		}
		return VoiceCall{}, false, fmt.Errorf("insert voice call: %w", err)
	}
	eventType := "voice." + status
	eventData := map[string]any{"to": call.ToNumber, "from": call.FromNumber}
	if mode == "test" {
		eventData["mode"] = "test"
	}
	if _, err := insertEventActorTx(ctx, tx, call.ProjectID, eventType, "voice_call", call.ID, eventData, in.Actor); err != nil {
		return VoiceCall{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return VoiceCall{}, false, fmt.Errorf("commit create voice call: %w", err)
	}
	return call, false, nil
}

func (s *Store) GetVoiceCall(ctx context.Context, projectID, mode, callID string) (VoiceCall, error) {
	c, err := scanVoiceCall(s.db.QueryRow(ctx, `
		SELECT `+voiceCallCols+` FROM voice_calls
		WHERE project_id = $1 AND mode = $2 AND id = $3`, projectID, voiceMode(mode), callID))
	if errors.Is(err, pgx.ErrNoRows) {
		return VoiceCall{}, ErrNotFound
	}
	if err != nil {
		return VoiceCall{}, fmt.Errorf("get voice call: %w", err)
	}
	return c, nil
}

type VoiceCallFilter struct {
	Mode     string
	Status   string
	SenderID string
	To       string
}

func (s *Store) ListVoiceCalls(ctx context.Context, projectID string, f VoiceCallFilter, cursor string, limit int) ([]VoiceCall, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	mode := voiceMode(f.Mode)
	args := []any{projectID, mode}
	where := "project_id = $1 AND mode = $2"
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
		if err := s.db.QueryRow(ctx, `SELECT created_at FROM voice_calls WHERE project_id = $1 AND mode = $2 AND id = $3`, projectID, mode, cursor).Scan(&cAt); err != nil {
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

func (s *Store) CancelVoiceCall(ctx context.Context, projectID, mode, callID string, actor EventActor) (VoiceCall, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return VoiceCall{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	cur, err := scanVoiceCall(tx.QueryRow(ctx, `
		SELECT `+voiceCallCols+` FROM voice_calls
		WHERE project_id = $1 AND mode = $2 AND id = $3 FOR UPDATE`, projectID, voiceMode(mode), callID))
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
		UPDATE voice_calls SET status = 'canceled', ended_at = COALESCE(ended_at, now()), updated_at = now()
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
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	type row struct{ id, projectID, to string }
	rows, err := tx.Query(ctx, `
		SELECT id, project_id, to_number FROM voice_calls
		WHERE mode = 'live' AND status = 'dialing' AND claimed_at IS NOT NULL
		  AND claimed_at < $1 AND provider_call_id IS NULL
		FOR UPDATE SKIP LOCKED`, time.Now().Add(-lease))
	if err != nil {
		return 0, fmt.Errorf("reclaim expired voice calls: %w", err)
	}
	var due []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.projectID, &r.to); err != nil {
			rows.Close()
			return 0, err
		}
		due = append(due, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	for _, r := range due {
		if _, err := tx.Exec(ctx, `
			UPDATE voice_calls
			SET status = 'queued', claimed_at = NULL, next_attempt_at = now(), updated_at = now()
			WHERE id = $1`, r.id); err != nil {
			return 0, err
		}
		if _, err := insertEventActorTx(ctx, tx, r.projectID, "voice.queued", "voice_call", r.id,
			map[string]any{"to": r.to, "reason": "lease_expired"}, EventActor{}); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return int64(len(due)), nil
}

func (s *Store) PromoteDueScheduledVoiceCalls(ctx context.Context) (int64, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	type row struct{ id, projectID, to string }
	rows, err := tx.Query(ctx, `
		SELECT id, project_id, to_number FROM voice_calls
		WHERE mode = 'live' AND status = 'scheduled' AND scheduled_at IS NOT NULL AND scheduled_at <= now()
		FOR UPDATE SKIP LOCKED`)
	if err != nil {
		return 0, fmt.Errorf("promote scheduled voice calls: %w", err)
	}
	var due []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.projectID, &r.to); err != nil {
			rows.Close()
			return 0, err
		}
		due = append(due, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	for _, r := range due {
		if _, err := tx.Exec(ctx, `
			UPDATE voice_calls
			SET status = 'queued', next_attempt_at = now(), updated_at = now()
			WHERE id = $1`, r.id); err != nil {
			return 0, err
		}
		if _, err := insertEventActorTx(ctx, tx, r.projectID, "voice.queued", "voice_call", r.id,
			map[string]any{"to": r.to, "reason": "scheduled_due"}, EventActor{}); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return int64(len(due)), nil
}

func (s *Store) ClaimVoiceCallBatch(ctx context.Context, limit int) ([]VoiceCall, error) {
	if limit <= 0 {
		limit = 10
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `
		WITH picked AS (
			SELECT id FROM voice_calls
			WHERE mode = 'live' AND status = 'queued' AND next_attempt_at <= now()
			ORDER BY next_attempt_at, created_at, id
			FOR UPDATE SKIP LOCKED
			LIMIT $1
		)
		UPDATE voice_calls v
		SET status = 'dialing', claimed_at = now(), attempts = v.attempts + 1, updated_at = now()
		FROM picked WHERE v.id = picked.id
		RETURNING `+prefixedVoiceCallCols("v"), limit)
	if err != nil {
		return nil, fmt.Errorf("claim voice batch: %w", err)
	}
	var out []VoiceCall
	for rows.Next() {
		c, err := scanVoiceCall(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, c := range out {
		if _, err := insertEventActorTx(ctx, tx, c.ProjectID, "voice.dialing", "voice_call", c.ID,
			map[string]any{"to": c.ToNumber, "attempt": c.Attempts}, EventActor{}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return out, nil
}

func prefixedVoiceCallCols(alias string) string {
	return fmt.Sprintf("%[1]s.id, %[1]s.project_id, %[1]s.mode, %[1]s.sender_id, %[1]s.to_number, %[1]s.from_number, %[1]s.tts_text, %[1]s.tts_voice, %[1]s.tts_language, %[1]s.audio_url, %[1]s.record, %[1]s.status, %[1]s.attempts, %[1]s.next_attempt_at, %[1]s.scheduled_at, %[1]s.provider_call_id, %[1]s.duration_seconds, %[1]s.recording_url, %[1]s.last_error, %[1]s.claimed_at, %[1]s.started_at, %[1]s.answered_at, %[1]s.ended_at, %[1]s.metadata, %[1]s.created_at, %[1]s.updated_at", alias)
}

func (s *Store) MarkVoiceCallDialed(ctx context.Context, callID, providerCallID, status string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var projectID, to, curStatus string
	err = tx.QueryRow(ctx, `
		SELECT project_id, to_number, status FROM voice_calls
		WHERE id = $1 AND mode = 'live' FOR UPDATE`, callID).Scan(&projectID, &to, &curStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if curStatus == "test" {
		return ErrVoiceCallTestMode
	}
	next := advanceVoiceStatus(curStatus, status)
	if next == "" || voiceStatusRank[next] == 0 {
		next = "dialing"
		if curStatus == "dialing" {
			next = "dialing"
		}
	}
	_, err = tx.Exec(ctx, `
		UPDATE voice_calls
		SET provider_call_id = $2, status = $3,
		    started_at = COALESCE(started_at, now()), claimed_at = NULL, updated_at = now()
		WHERE id = $1`, callID, providerCallID, next)
	if err != nil {
		return err
	}
	if next != curStatus {
		if _, err := insertEventActorTx(ctx, tx, projectID, "voice."+next, "voice_call", callID,
			map[string]any{"to": to, "provider_call_id": providerCallID}, EventActor{}); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) MarkVoiceCallSuppressed(ctx context.Context, callID string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var projectID, to, curStatus string
	err = tx.QueryRow(ctx, `
		SELECT project_id, to_number, status FROM voice_calls
		WHERE id = $1 AND mode = 'live' FOR UPDATE`, callID).Scan(&projectID, &to, &curStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if voiceTerminal(curStatus) {
		return tx.Commit(ctx)
	}
	_, err = tx.Exec(ctx, `
		UPDATE voice_calls
		SET status = 'suppressed', claimed_at = NULL, ended_at = COALESCE(ended_at, now()), updated_at = now()
		WHERE id = $1`, callID)
	if err != nil {
		return err
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "voice.suppressed", "voice_call", callID, map[string]any{"to": to}, EventActor{}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) MarkVoiceCallRetry(ctx context.Context, callID, detail string, delay time.Duration) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var projectID, to, curStatus string
	var attempts int
	err = tx.QueryRow(ctx, `
		SELECT project_id, to_number, status, attempts FROM voice_calls
		WHERE id = $1 AND mode = 'live' FOR UPDATE`, callID).Scan(&projectID, &to, &curStatus, &attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if voiceTerminal(curStatus) {
		return tx.Commit(ctx)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE voice_calls
		SET status = 'queued', claimed_at = NULL, last_error = $2, next_attempt_at = $3, updated_at = now()
		WHERE id = $1`, callID, detail, time.Now().Add(delay)); err != nil {
		return err
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "voice.queued", "voice_call", callID,
		map[string]any{"to": to, "detail": detail, "attempts": attempts, "reason": "transient_error"}, EventActor{}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) MarkVoiceCallFailed(ctx context.Context, callID, detail string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var projectID, to, curStatus string
	err = tx.QueryRow(ctx, `
		SELECT project_id, to_number, status FROM voice_calls
		WHERE id = $1 AND mode = 'live' FOR UPDATE`, callID).Scan(&projectID, &to, &curStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if voiceTerminal(curStatus) {
		return tx.Commit(ctx)
	}
	_, err = tx.Exec(ctx, `
		UPDATE voice_calls
		SET status = 'failed', claimed_at = NULL, last_error = $2, ended_at = COALESCE(ended_at, now()), updated_at = now()
		WHERE id = $1`, callID, detail)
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
// Status moves forward only: a late or out-of-order callback is recorded as an event
// and may fill duration/recording metadata, but never regresses a terminal or
// more-advanced status. Returns (found, error).
func (s *Store) ApplyVoiceCallStatus(ctx context.Context, u VoiceStatusUpdate) (bool, error) {
	if !VoiceStatusKnown(u.Status) {
		return false, nil
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var callID, projectID, to, curStatus string
	err = tx.QueryRow(ctx, `
		SELECT id, project_id, to_number, status FROM voice_calls
		WHERE sender_id = $1 AND provider_call_id = $2 AND mode = 'live'
		ORDER BY created_at DESC, id DESC LIMIT 1 FOR UPDATE`,
		u.SenderID, u.ProviderCallID,
	).Scan(&callID, &projectID, &to, &curStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, tx.Commit(ctx)
	}
	if err != nil {
		return false, err
	}
	next := advanceVoiceStatus(curStatus, u.Status)
	rank := voiceStatusRank[next]
	started := rank >= voiceStatusRank["dialing"]
	answered := next == "in_progress" || next == "completed"
	ended := voiceTerminal(next) && next != "test"
	_, err = tx.Exec(ctx, `
		UPDATE voice_calls
		SET status = $2,
		    duration_seconds = COALESCE($3, duration_seconds),
		    recording_url = COALESCE($4, recording_url),
		    started_at = CASE WHEN $5 THEN COALESCE(started_at, now()) ELSE started_at END,
		    answered_at = CASE WHEN $6 THEN COALESCE(answered_at, now()) ELSE answered_at END,
		    ended_at = CASE WHEN $7 THEN COALESCE(ended_at, now()) ELSE ended_at END,
		    updated_at = now()
		WHERE id = $1`,
		callID, next, u.DurationSeconds, u.RecordingURL, started, answered, ended)
	if err != nil {
		return false, err
	}
	data := map[string]any{
		"to":               to,
		"provider_call_id": u.ProviderCallID,
		"applied":          next != curStatus,
		"status":           next,
	}
	if voiceTerminal(curStatus) {
		data["late"] = true
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "voice."+u.Status, "voice_call", callID, data, EventActor{}); err != nil {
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
		DO UPDATE SET status = CASE
				WHEN voice_inbound_calls.status IN ('completed', 'busy', 'no_answer', 'failed', 'canceled', 'suppressed') THEN voice_inbound_calls.status
				WHEN EXCLUDED.status IN ('completed', 'busy', 'no_answer', 'failed', 'canceled', 'suppressed') THEN EXCLUDED.status
				WHEN EXCLUDED.status = 'in_progress' AND voice_inbound_calls.status <> 'in_progress' THEN 'in_progress'
				WHEN EXCLUDED.status = 'ringing' AND voice_inbound_calls.status IN ('queued', 'scheduled', 'dialing') THEN 'ringing'
				ELSE voice_inbound_calls.status
			END,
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
