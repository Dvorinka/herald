package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
)

// SenderIdentity is a configured outbound sending address for a project.
type SenderIdentity struct {
	ID          string
	ProjectID   string
	Email       string
	DisplayName string
	ReplyTo     string
	IsDefault   bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

const senderColumns = `id, project_id, email, display_name, reply_to, is_default, created_at, updated_at`

func scanSender(row pgx.Row) (SenderIdentity, error) {
	var s SenderIdentity
	err := row.Scan(&s.ID, &s.ProjectID, &s.Email, &s.DisplayName, &s.ReplyTo, &s.IsDefault, &s.CreatedAt, &s.UpdatedAt)
	return s, err
}

func (s *Store) ListSenderIdentities(ctx context.Context, projectID string) ([]SenderIdentity, error) {
	rows, err := s.db.Query(ctx, `
		SELECT `+senderColumns+` FROM sender_identities
		WHERE project_id = $1
		ORDER BY is_default DESC, created_at ASC, id ASC`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list sender identities: %w", err)
	}
	defer rows.Close()
	out := []SenderIdentity{}
	for rows.Next() {
		si, err := scanSender(rows)
		if err != nil {
			return nil, fmt.Errorf("scan sender identity: %w", err)
		}
		out = append(out, si)
	}
	return out, rows.Err()
}

func (s *Store) GetSenderIdentity(ctx context.Context, projectID, senderID string) (SenderIdentity, error) {
	si, err := scanSender(s.db.QueryRow(ctx, `
		SELECT `+senderColumns+` FROM sender_identities
		WHERE project_id = $1 AND id = $2`, projectID, senderID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SenderIdentity{}, ErrNotFound
	}
	if err != nil {
		return SenderIdentity{}, fmt.Errorf("get sender identity: %w", err)
	}
	return si, nil
}

func (s *Store) GetDefaultSenderIdentity(ctx context.Context, projectID string) (SenderIdentity, error) {
	si, err := scanSender(s.db.QueryRow(ctx, `
		SELECT `+senderColumns+` FROM sender_identities
		WHERE project_id = $1 AND is_default = TRUE
		LIMIT 1`, projectID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SenderIdentity{}, ErrNotFound
	}
	if err != nil {
		return SenderIdentity{}, fmt.Errorf("get default sender identity: %w", err)
	}
	return si, nil
}

func (s *Store) CreateSenderIdentity(ctx context.Context, projectID, email, displayName, replyTo string, isDefault bool) (SenderIdentity, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SenderIdentity{}, fmt.Errorf("begin create sender identity: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM sender_identities WHERE project_id = $1`, projectID).Scan(&count); err != nil {
		return SenderIdentity{}, fmt.Errorf("count sender identities: %w", err)
	}
	if count == 0 {
		isDefault = true
	}
	if isDefault {
		if _, err := tx.Exec(ctx, `UPDATE sender_identities SET is_default = FALSE, updated_at = now() WHERE project_id = $1 AND is_default = TRUE`, projectID); err != nil {
			return SenderIdentity{}, fmt.Errorf("clear default sender identity: %w", err)
		}
	}
	si, err := scanSender(tx.QueryRow(ctx, `
		INSERT INTO sender_identities (id, project_id, email, display_name, reply_to, is_default)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING `+senderColumns, id.New("snd"), projectID, email, displayName, replyTo, isDefault))
	if isUniqueViolation(err) {
		return SenderIdentity{}, ErrExists
	}
	if err != nil {
		return SenderIdentity{}, fmt.Errorf("insert sender identity: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return SenderIdentity{}, fmt.Errorf("commit create sender identity: %w", err)
	}
	return si, nil
}

func (s *Store) UpdateSenderIdentity(ctx context.Context, projectID, senderID string, displayName, replyTo *string, isDefault *bool) (SenderIdentity, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SenderIdentity{}, fmt.Errorf("begin update sender identity: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	cur, err := scanSender(tx.QueryRow(ctx, `
		SELECT `+senderColumns+` FROM sender_identities
		WHERE project_id = $1 AND id = $2 FOR UPDATE`, projectID, senderID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SenderIdentity{}, ErrNotFound
	}
	if err != nil {
		return SenderIdentity{}, fmt.Errorf("load sender identity: %w", err)
	}
	if displayName != nil {
		cur.DisplayName = *displayName
	}
	if replyTo != nil {
		cur.ReplyTo = *replyTo
	}
	if isDefault != nil {
		if *isDefault {
			if _, err := tx.Exec(ctx, `UPDATE sender_identities SET is_default = FALSE, updated_at = now() WHERE project_id = $1 AND is_default = TRUE AND id <> $2`, projectID, senderID); err != nil {
				return SenderIdentity{}, fmt.Errorf("clear previous default sender: %w", err)
			}
			cur.IsDefault = true
		} else {
			cur.IsDefault = false
		}
	}
	out, err := scanSender(tx.QueryRow(ctx, `
		UPDATE sender_identities
		SET display_name = $3, reply_to = $4, is_default = $5, updated_at = now()
		WHERE project_id = $1 AND id = $2
		RETURNING `+senderColumns, projectID, senderID, cur.DisplayName, cur.ReplyTo, cur.IsDefault))
	if err != nil {
		return SenderIdentity{}, fmt.Errorf("update sender identity: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return SenderIdentity{}, fmt.Errorf("commit update sender identity: %w", err)
	}
	return out, nil
}

func (s *Store) DeleteSenderIdentity(ctx context.Context, projectID, senderID string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete sender identity: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var wasDefault bool
	err = tx.QueryRow(ctx, `DELETE FROM sender_identities WHERE project_id = $1 AND id = $2 RETURNING is_default`, projectID, senderID).Scan(&wasDefault)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("delete sender identity: %w", err)
	}
	if wasDefault {
		if _, err := tx.Exec(ctx, `
			UPDATE sender_identities
			SET is_default = TRUE, updated_at = now()
			WHERE id = (
				SELECT id FROM sender_identities
				WHERE project_id = $1
				ORDER BY created_at ASC, id ASC
				LIMIT 1
			)`, projectID); err != nil {
			return fmt.Errorf("promote next default sender: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit delete sender identity: %w", err)
	}
	return nil
}
