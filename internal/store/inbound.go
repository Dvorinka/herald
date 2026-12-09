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

type InboundMessage struct {
	ID                 string
	ProjectID          string
	Status             string
	Source             string
	EnvelopeRecipients []string
	From               *string
	Subject            *string
	MessageID          *string
	InReplyTo          *string
	HeaderDate         *time.Time
	Headers            []map[string]string
	SizeBytes          int
	SHA256             []byte
	Raw                []byte
	ParseError         *string
	ReceivedAt         time.Time
	ProcessedAt        *time.Time
}

const inboundColumns = `id, project_id, status, source, envelope_recipients, mail_from, subject, message_id,
	in_reply_to, header_date, headers, size_bytes, sha256, parse_error, received_at, processed_at`

func scanInbound(row pgx.Row) (InboundMessage, error) {
	var m InboundMessage
	var headersRaw []byte
	err := row.Scan(&m.ID, &m.ProjectID, &m.Status, &m.Source, &m.EnvelopeRecipients, &m.From, &m.Subject,
		&m.MessageID, &m.InReplyTo, &m.HeaderDate, &headersRaw, &m.SizeBytes, &m.SHA256, &m.ParseError, &m.ReceivedAt, &m.ProcessedAt)
	if err != nil {
		return InboundMessage{}, err
	}
	m.Headers = []map[string]string{}
	if len(headersRaw) > 0 {
		if err := json.Unmarshal(headersRaw, &m.Headers); err != nil {
			return InboundMessage{}, fmt.Errorf("inbound headers json: %w", err)
		}
	}
	return m, nil
}

// StoreInboundRaw commits the raw bytes and envelope before anything parses
// or acknowledges the source. The boolean reports a duplicate retry.
func (s *Store) StoreInboundRaw(ctx context.Context, projectID, source string, recipients []string, raw []byte, sha []byte) (InboundMessage, bool, error) {
	m := InboundMessage{ID: id.New("in"), ProjectID: projectID, Status: "received", Source: source, EnvelopeRecipients: recipients, SizeBytes: len(raw), SHA256: sha, Raw: raw}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return InboundMessage{}, false, err
	}
	defer tx.Rollback(ctx)
	err = tx.QueryRow(ctx, `
		INSERT INTO inbound_messages (id, project_id, status, source, envelope_recipients, size_bytes, sha256, raw)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING received_at`, m.ID, projectID, m.Status, source, recipients, m.SizeBytes, sha, raw,
	).Scan(&m.ReceivedAt)
	if isUniqueViolation(err) {
		if err := tx.Rollback(ctx); err != nil {
			return InboundMessage{}, false, err
		}
		existing, err := s.inboundByHash(ctx, projectID, sha)
		if err != nil {
			return InboundMessage{}, false, err
		}
		return existing, true, nil
	}
	if err != nil {
		return InboundMessage{}, false, fmt.Errorf("store inbound raw: %w", err)
	}
	ev, err := insertEventTx(ctx, tx, projectID, "inbound.stored", "inbound", m.ID, map[string]any{
		"detail": "Raw message stored before the source was acknowledged",
		"source": source,
	})
	if err != nil {
		return InboundMessage{}, false, err
	}
	_ = ev
	if err := tx.Commit(ctx); err != nil {
		return InboundMessage{}, false, fmt.Errorf("commit inbound raw: %w", err)
	}
	return m, false, nil
}

func (s *Store) inboundByHash(ctx context.Context, projectID string, sha []byte) (InboundMessage, error) {
	m, err := scanInbound(s.db.QueryRow(ctx, `SELECT `+inboundColumns+` FROM inbound_messages WHERE project_id = $1 AND sha256 = $2`, projectID, sha))
	if errors.Is(err, pgx.ErrNoRows) {
		return InboundMessage{}, ErrNotFound
	}
	if err != nil {
		return InboundMessage{}, fmt.Errorf("read duplicate inbound: %w", err)
	}
	return m, nil
}

type InboundParsed struct {
	From       *string
	Subject    *string
	MessageID  *string
	InReplyTo  *string
	HeaderDate *time.Time
	Headers    []map[string]string
	ParseError *string
}

// CompleteInboundParse records the parse result after the raw commit. A parse
// failure never deletes or mutates the raw bytes.
func (s *Store) CompleteInboundParse(ctx context.Context, messageID string, parsed InboundParsed) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	headersRaw, _ := json.Marshal(parsed.Headers)
	status := "parsed"
	if parsed.ParseError != nil {
		status = "failed"
	}
	var projectID string
	err = tx.QueryRow(ctx, `
		UPDATE inbound_messages SET status = $2, mail_from = $3, subject = $4, message_id = $5,
			in_reply_to = $6, header_date = $7, headers = $8, parse_error = $9, processed_at = now()
		WHERE id = $1 RETURNING project_id`,
		messageID, status, parsed.From, parsed.Subject, parsed.MessageID, parsed.InReplyTo, parsed.HeaderDate, string(headersRaw), parsed.ParseError,
	).Scan(&projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("complete inbound parse: %w", err)
	}
	typ := "inbound.received"
	detail := "Raw message stored and parsed"
	if status == "failed" {
		typ = "inbound.parse_failed"
		detail = "Raw message stored, but its headers could not be parsed"
	}
	ev, err := insertEventTx(ctx, tx, projectID, typ, "inbound", messageID, map[string]any{
		"detail": detail, "inbound_id": messageID,
	})
	if err != nil {
		return err
	}
	_ = ev
	return tx.Commit(ctx)
}

func (s *Store) GetInbound(ctx context.Context, projectID, messageID string) (InboundMessage, error) {
	m, err := scanInbound(s.db.QueryRow(ctx, `SELECT `+inboundColumns+` FROM inbound_messages WHERE project_id = $1 AND id = $2`, projectID, messageID))
	if errors.Is(err, pgx.ErrNoRows) {
		return InboundMessage{}, ErrNotFound
	}
	if err != nil {
		return InboundMessage{}, fmt.Errorf("read inbound: %w", err)
	}
	return m, nil
}

func (s *Store) GetInboundRaw(ctx context.Context, projectID, messageID string) ([]byte, error) {
	var raw []byte
	err := s.db.QueryRow(ctx, `SELECT raw FROM inbound_messages WHERE project_id = $1 AND id = $2`, projectID, messageID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read inbound raw: %w", err)
	}
	return raw, nil
}

func (s *Store) ListInbound(ctx context.Context, projectID, status, cursor string, limit int) ([]InboundMessage, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{projectID}
	where := "project_id = $1"
	if status != "" {
		args = append(args, status)
		where += fmt.Sprintf(" AND status = $%d", len(args))
	}
	if cursor != "" {
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM inbound_messages WHERE project_id = $1 AND id = $2)`, projectID, cursor).Scan(&exists); err != nil {
			return nil, "", err
		}
		if !exists {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, cursor)
		where += fmt.Sprintf(" AND id < $%d", len(args))
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(ctx, `SELECT `+inboundColumns+` FROM inbound_messages WHERE `+where+`
		ORDER BY id DESC LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, "", fmt.Errorf("list inbound: %w", err)
	}
	defer rows.Close()
	var out []InboundMessage
	for rows.Next() {
		m, err := scanInbound(rows)
		if err != nil {
			return nil, "", fmt.Errorf("scan inbound: %w", err)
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
