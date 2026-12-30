package store

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
)

// Verification is one cross-channel OTP challenge row. CodeHash and CodeSalt
// stay internal and are never serialized by the API layer.
type Verification struct {
	ID          string
	ProjectID   string
	Mode        string
	Channel     string
	Recipient   string
	CodeHash    []byte
	CodeSalt    []byte
	Status      string
	Attempts    int
	MaxAttempts int
	MessageID   *string
	Metadata    json.RawMessage
	ExpiresAt   time.Time
	VerifiedAt  *time.Time
	CreatedAt   time.Time
}

const verificationCols = `id, project_id, mode, channel, recipient, code_hash, code_salt, status, attempts, max_attempts, message_id, metadata, expires_at, verified_at, created_at`

func scanVerification(row pgx.Row) (Verification, error) {
	var v Verification
	var meta []byte
	err := row.Scan(
		&v.ID, &v.ProjectID, &v.Mode, &v.Channel, &v.Recipient,
		&v.CodeHash, &v.CodeSalt, &v.Status, &v.Attempts, &v.MaxAttempts,
		&v.MessageID, &meta, &v.ExpiresAt, &v.VerifiedAt, &v.CreatedAt,
	)
	if len(meta) == 0 {
		v.Metadata = json.RawMessage("{}")
	} else {
		v.Metadata = json.RawMessage(meta)
	}
	return v, err
}

// ErrVerificationRateLimited signals the per-destination burst or daily cap
// was reached. The check and the insert share one advisory-locked transaction
// so concurrent requests cannot jump past the cap.
var ErrVerificationRateLimited = errors.New("verification rate limited")

type CreateVerificationInput struct {
	ID          string // optional pre-generated id; empty mints one
	ProjectID   string
	Mode        string
	Channel     string
	Recipient   string
	CodeHash    []byte
	CodeSalt    []byte
	MaxAttempts int
	MessageID   *string
	Metadata    json.RawMessage
	ExpiresAt   time.Time
	Actor       EventActor
	// BurstLimit/BurstWindow and DailyLimit/DailyWindow cap how many
	// challenges one destination may receive. Zero disables that cap.
	BurstLimit  int
	BurstWindow time.Duration
	DailyLimit  int
	DailyWindow time.Duration
}

// VerificationRateLimited reports whether destination has received limit
// challenges since `since`, including rows in any status: canceling or
// resolving a challenge never resets the budget.
func verificationRateLimited(ctx context.Context, tx pgx.Tx, in CreateVerificationInput, limit int, since time.Time) (bool, error) {
	var count int
	err := tx.QueryRow(ctx, `
		SELECT count(*) FROM verifications
		WHERE project_id = $1 AND mode = $2 AND channel = $3 AND recipient = $4
		  AND created_at >= $5`,
		in.ProjectID, in.Mode, in.Channel, in.Recipient, since,
	).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("count recent verifications: %w", err)
	}
	return count >= limit, nil
}

// CreateVerification persists a new pending OTP challenge and records
// verification.created in the same transaction.
func (s *Store) CreateVerification(ctx context.Context, in CreateVerificationInput) (Verification, error) {
	meta := in.Metadata
	if len(meta) == 0 {
		meta = json.RawMessage("{}")
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Verification{}, fmt.Errorf("begin create verification: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if (in.BurstLimit > 0 && in.BurstWindow > 0) || (in.DailyLimit > 0 && in.DailyWindow > 0) {
		// Serialize inserts for one destination inside the transaction:
		// the count below is only exact if concurrent requests for the same
		// destination wait for each other.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
			in.ProjectID+"|"+in.Mode+"|"+in.Channel+"|"+in.Recipient); err != nil {
			return Verification{}, fmt.Errorf("lock verification destination: %w", err)
		}
		if in.BurstLimit > 0 && in.BurstWindow > 0 {
			limited, err := verificationRateLimited(ctx, tx, in, in.BurstLimit, time.Now().Add(-in.BurstWindow))
			if err != nil {
				return Verification{}, err
			}
			if limited {
				return Verification{}, ErrVerificationRateLimited
			}
		}
		if in.DailyLimit > 0 && in.DailyWindow > 0 {
			limited, err := verificationRateLimited(ctx, tx, in, in.DailyLimit, time.Now().Add(-in.DailyWindow))
			if err != nil {
				return Verification{}, err
			}
			if limited {
				return Verification{}, ErrVerificationRateLimited
			}
		}
	}

	vid := in.ID
	if vid == "" {
		vid = id.New("ver")
	}
	v, err := scanVerification(tx.QueryRow(ctx, `
		INSERT INTO verifications (id, project_id, mode, channel, recipient, code_hash, code_salt, status, attempts, max_attempts, message_id, metadata, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'pending', 0, $8, $9, $10, $11)
		RETURNING `+verificationCols,
		vid, in.ProjectID, in.Mode, in.Channel, in.Recipient, in.CodeHash, in.CodeSalt,
		in.MaxAttempts, in.MessageID, []byte(meta), in.ExpiresAt,
	))
	if err != nil {
		return Verification{}, fmt.Errorf("insert verification: %w", err)
	}
	data := map[string]any{"channel": v.Channel, "to": v.Recipient, "mode": v.Mode}
	if v.MessageID != nil {
		data["message_id"] = *v.MessageID
	}
	if _, err := insertEventActorTx(ctx, tx, v.ProjectID, "verification.created", "verification", v.ID, data, in.Actor); err != nil {
		return Verification{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Verification{}, fmt.Errorf("commit create verification: %w", err)
	}
	return v, nil
}

// SetVerificationMessage attaches the dispatched message/call id to a
// verification that was persisted before dispatch.
func (s *Store) SetVerificationMessage(ctx context.Context, projectID, mode, verID, messageID string) (Verification, error) {
	v, err := scanVerification(s.db.QueryRow(ctx, `
		UPDATE verifications SET message_id = $4
		WHERE project_id = $1 AND mode = $2 AND id = $3
		RETURNING `+verificationCols, projectID, mode, verID, messageID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Verification{}, ErrNotFound
	}
	if err != nil {
		return Verification{}, fmt.Errorf("attach verification message: %w", err)
	}
	return v, nil
}

// FailVerification marks a pending challenge failed (for example when its
// dispatch could not be queued) and records verification.failed.
func (s *Store) FailVerification(ctx context.Context, projectID, mode, verID, detail string, actor EventActor) (Verification, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Verification{}, fmt.Errorf("begin fail verification: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	v, err := scanVerification(tx.QueryRow(ctx, `
		SELECT `+verificationCols+` FROM verifications
		WHERE project_id = $1 AND mode = $2 AND id = $3 FOR UPDATE`, projectID, mode, verID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Verification{}, ErrNotFound
	}
	if err != nil {
		return Verification{}, err
	}
	if v.Status != "pending" {
		return v, tx.Commit(ctx)
	}
	v, err = scanVerification(tx.QueryRow(ctx, `
		UPDATE verifications SET status = 'failed'
		WHERE id = $1 RETURNING `+verificationCols, v.ID))
	if err != nil {
		return Verification{}, err
	}
	if _, err := insertEventActorTx(ctx, tx, v.ProjectID, "verification.failed", "verification", v.ID,
		map[string]any{"channel": v.Channel, "to": v.Recipient, "detail": detail}, actor); err != nil {
		return Verification{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Verification{}, err
	}
	return v, nil
}

// GetVerification loads one verification scoped to project and mode.
func (s *Store) GetVerification(ctx context.Context, projectID, mode, verID string) (Verification, error) {
	v, err := scanVerification(s.db.QueryRow(ctx, `
		SELECT `+verificationCols+` FROM verifications
		WHERE project_id = $1 AND mode = $2 AND id = $3`, projectID, mode, verID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Verification{}, ErrNotFound
	}
	if err != nil {
		return Verification{}, fmt.Errorf("get verification: %w", err)
	}
	return v, nil
}

// VerificationFilter filters ListVerifications.
type VerificationFilter struct {
	Mode    string
	Status  string
	Channel string
	To      string
}

// ListVerifications returns a newest-first cursor page of verifications.
func (s *Store) ListVerifications(ctx context.Context, projectID string, f VerificationFilter, cursor string, limit int) ([]Verification, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{projectID, f.Mode}
	where := "project_id = $1 AND mode = $2"
	if f.Status != "" {
		args = append(args, f.Status)
		where += fmt.Sprintf(" AND status = $%d", len(args))
	}
	if f.Channel != "" {
		args = append(args, f.Channel)
		where += fmt.Sprintf(" AND channel = $%d", len(args))
	}
	if f.To != "" {
		args = append(args, f.To)
		where += fmt.Sprintf(" AND recipient = $%d", len(args))
	}
	if cursor != "" {
		var cAt time.Time
		if err := s.db.QueryRow(ctx, `SELECT created_at FROM verifications WHERE project_id = $1 AND mode = $2 AND id = $3`, projectID, f.Mode, cursor).Scan(&cAt); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, "", ErrInvalidCursor
			}
			return nil, "", fmt.Errorf("lookup verification cursor: %w", err)
		}
		args = append(args, cAt, cursor)
		where += fmt.Sprintf(" AND (created_at, id) < ($%d, $%d)", len(args)-1, len(args))
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(ctx, `
		SELECT `+verificationCols+` FROM verifications
		WHERE `+where+`
		ORDER BY created_at DESC, id DESC
		LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, "", fmt.Errorf("list verifications: %w", err)
	}
	defer rows.Close()
	out := make([]Verification, 0, min(limit, 32))
	for rows.Next() {
		v, err := scanVerification(rows)
		if err != nil {
			return nil, "", fmt.Errorf("scan verification: %w", err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, "", fmt.Errorf("iterate verifications: %w", err)
	}
	next := ""
	if len(out) > limit {
		next = out[limit-1].ID
		out = out[:limit]
	}
	return out, next, nil
}

// CheckVerification atomically validates a candidate HMAC digest under row
// lock so concurrent guesses cannot bypass max_attempts.
func (s *Store) CheckVerification(ctx context.Context, projectID, mode, verID string, digestFn func(salt []byte) []byte, actor EventActor) (Verification, bool, error) {
	return s.CheckVerificationAny(ctx, projectID, mode, verID, func(salt, hash []byte) bool {
		return subtle.ConstantTimeCompare(digestFn(salt), hash) == 1
	}, actor)
}

// CheckVerificationAny is CheckVerification accepting any caller-defined
// constant-time matcher (used to verify derived subkeys and legacy raw keys
// across a rotated keyring).
func (s *Store) CheckVerificationAny(ctx context.Context, projectID, mode, verID string, matchFn func(salt, hash []byte) bool, actor EventActor) (Verification, bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Verification{}, false, fmt.Errorf("begin check verification: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var dbNow time.Time
	if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&dbNow); err != nil {
		return Verification{}, false, fmt.Errorf("read db clock: %w", err)
	}
	v, err := scanVerification(tx.QueryRow(ctx, `
		SELECT `+verificationCols+` FROM verifications
		WHERE project_id = $1 AND mode = $2 AND id = $3
		FOR UPDATE`, projectID, mode, verID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Verification{}, false, ErrNotFound
	}
	if err != nil {
		return Verification{}, false, fmt.Errorf("lock verification: %w", err)
	}
	if v.Status != "pending" {
		return v, false, tx.Commit(ctx)
	}
	if !dbNow.Before(v.ExpiresAt) {
		v, err = scanVerification(tx.QueryRow(ctx, `
			UPDATE verifications SET status = 'expired'
			WHERE id = $1 RETURNING `+verificationCols, v.ID))
		if err != nil {
			return Verification{}, false, fmt.Errorf("expire verification: %w", err)
		}
		if _, err := insertEventActorTx(ctx, tx, v.ProjectID, "verification.expired", "verification", v.ID, map[string]any{"channel": v.Channel, "to": v.Recipient}, actor); err != nil {
			return Verification{}, false, err
		}
		return v, false, tx.Commit(ctx)
	}

	if matchFn(v.CodeSalt, v.CodeHash) {
		v, err = scanVerification(tx.QueryRow(ctx, `
			UPDATE verifications SET status = 'verified', verified_at = now()
			WHERE id = $1 RETURNING `+verificationCols, v.ID))
		if err != nil {
			return Verification{}, false, fmt.Errorf("verify verification: %w", err)
		}
		if _, err := insertEventActorTx(ctx, tx, v.ProjectID, "verification.verified", "verification", v.ID, map[string]any{"channel": v.Channel, "to": v.Recipient}, actor); err != nil {
			return Verification{}, false, err
		}
		return v, true, tx.Commit(ctx)
	}

	nextAttempts := v.Attempts + 1
	nextStatus := "pending"
	if nextAttempts >= v.MaxAttempts {
		nextStatus = "failed"
	}
	v, err = scanVerification(tx.QueryRow(ctx, `
		UPDATE verifications SET attempts = $2, status = $3
		WHERE id = $1 RETURNING `+verificationCols, v.ID, nextAttempts, nextStatus))
	if err != nil {
		return Verification{}, false, fmt.Errorf("record failed verification attempt: %w", err)
	}
	if nextStatus == "failed" {
		if _, err := insertEventActorTx(ctx, tx, v.ProjectID, "verification.failed", "verification", v.ID, map[string]any{"channel": v.Channel, "to": v.Recipient, "attempts": v.Attempts}, actor); err != nil {
			return Verification{}, false, err
		}
	}
	return v, false, tx.Commit(ctx)
}

// ErrVerificationNotPending signals a cancel attempt on an already-resolved challenge.
var ErrVerificationNotPending = errors.New("verification is not pending")

// CancelVerification moves a pending challenge to canceled.
func (s *Store) CancelVerification(ctx context.Context, projectID, mode, verID string, actor EventActor) (Verification, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Verification{}, fmt.Errorf("begin cancel verification: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	v, err := scanVerification(tx.QueryRow(ctx, `
		SELECT `+verificationCols+` FROM verifications
		WHERE project_id = $1 AND mode = $2 AND id = $3
		FOR UPDATE`, projectID, mode, verID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Verification{}, ErrNotFound
	}
	if err != nil {
		return Verification{}, fmt.Errorf("lock verification: %w", err)
	}
	if v.Status != "pending" {
		return Verification{}, ErrVerificationNotPending
	}
	v, err = scanVerification(tx.QueryRow(ctx, `
		UPDATE verifications SET status = 'canceled'
		WHERE id = $1 RETURNING `+verificationCols, v.ID))
	if err != nil {
		return Verification{}, fmt.Errorf("cancel verification: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, v.ProjectID, "verification.canceled", "verification", v.ID, map[string]any{"channel": v.Channel, "to": v.Recipient}, actor); err != nil {
		return Verification{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Verification{}, fmt.Errorf("commit cancel verification: %w", err)
	}
	return v, nil
}
