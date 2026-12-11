package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
	"github.com/Dvorinka/herald/internal/messageid"
)

type InboundMessage struct {
	ID                 string
	ProjectID          string
	Status             string
	Source             string
	EnvelopeRecipients []string
	From               *string
	To                 []string
	Cc                 []string
	Subject            *string
	MessageID          *string
	InReplyTo          *string
	ReferenceIDs       []string
	RepliedEmailID     *string
	HeaderDate         *time.Time
	Headers            []map[string]string
	SizeBytes          int
	SHA256             []byte
	DedupeHash         []byte
	DuplicateOf        *string
	Raw                []byte
	ParseError         *string
	ReceivedAt         time.Time
	ProcessedAt        *time.Time
	// PusherAPIKeyID is the key that pushed this message (null for session
	// pushes, keyless transports and pre-migration rows).
	// PusherAPIKeyName is resolved on detail reads only. PusherIP is the
	// TCP peer herald accepted the push from.
	PusherAPIKeyID   *string
	PusherAPIKeyName *string
	PusherIP         *string
}

const inboundColumns = `id, project_id, status, source, envelope_recipients, mail_from, mail_to, mail_cc, subject, message_id,
	in_reply_to, reference_ids, replied_email_id, header_date, headers, size_bytes, sha256, dedupe_hash, duplicate_of, parse_error, received_at, processed_at,
	pusher_api_key_id, pusher_ip`

func scanInbound(row pgx.Row) (InboundMessage, error) {
	var m InboundMessage
	var headersRaw []byte
	err := row.Scan(&m.ID, &m.ProjectID, &m.Status, &m.Source, &m.EnvelopeRecipients, &m.From, &m.To, &m.Cc, &m.Subject,
		&m.MessageID, &m.InReplyTo, &m.ReferenceIDs, &m.RepliedEmailID, &m.HeaderDate, &headersRaw, &m.SizeBytes, &m.SHA256, &m.DedupeHash, &m.DuplicateOf, &m.ParseError, &m.ReceivedAt, &m.ProcessedAt,
		&m.PusherAPIKeyID, &m.PusherIP)
	if err != nil {
		return InboundMessage{}, err
	}
	if m.EnvelopeRecipients == nil {
		m.EnvelopeRecipients = []string{}
	}
	if m.To == nil {
		m.To = []string{}
	}
	if m.Cc == nil {
		m.Cc = []string{}
	}
	if m.ReferenceIDs == nil {
		m.ReferenceIDs = []string{}
	}
	m.Headers = []map[string]string{}
	if len(headersRaw) > 0 {
		if err := json.Unmarshal(headersRaw, &m.Headers); err != nil {
			return InboundMessage{}, fmt.Errorf("inbound headers json: %w", err)
		}
	}
	return m, nil
}

// StoreInboundRaw commits the raw bytes and envelope before acknowledging
// the source. The boolean reports a duplicate retry. Byte-identical retries
// are not stored twice. A transport-shifted copy is stored as a duplicate row
// when Message-ID and the end-to-end content fingerprint both match; distinct
// content is always stored and processed as new mail. pusherAPIKeyID and
// pusherIP name the caller that pushed this copy; both empty stores NULL
// (session pushes, keyless transports). A byte-identical retry returns the
// existing row, so its first pusher stands.
func (s *Store) StoreInboundRaw(ctx context.Context, projectID, source string, recipients []string, raw []byte, sha, dedupeHash []byte, messageID *string, pusherAPIKeyID, pusherIP string) (InboundMessage, bool, error) {
	if existing, err := s.inboundExact(ctx, projectID, sha); err == nil {
		return existing, true, nil
	} else if !errors.Is(err, ErrNotFound) {
		return InboundMessage{}, false, err
	}

	duplicateOf, err := s.inboundEquivalentID(ctx, projectID, dedupeHash, messageID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return InboundMessage{}, false, err
	}
	m := inboundRawMessage(projectID, source, recipients, raw, sha, dedupeHash, messageID, pusherAPIKeyID, pusherIP)
	if duplicateOf != "" {
		m.Status = "duplicate"
		m.DuplicateOf = &duplicateOf
	}
	if err := s.insertInboundRaw(ctx, &m); err == nil {
		return m, m.DuplicateOf != nil, nil
	} else if !isUniqueViolation(err) {
		return InboundMessage{}, false, err
	}

	// The pre-check and insert are not one lookup-or-insert primitive, so a
	// concurrent copy can win the race. Re-read after the unique violation:
	// exact bytes mean no new row is needed; a new canonical row means this
	// copy must be retried as a stored duplicate rather than dropped.
	if existing, err := s.inboundExact(ctx, projectID, sha); err == nil {
		return existing, true, nil
	} else if !errors.Is(err, ErrNotFound) {
		return InboundMessage{}, false, err
	}
	if m.DuplicateOf != nil {
		return InboundMessage{}, false, fmt.Errorf("store inbound duplicate: unique violation without a matching byte hash")
	}
	canonicalID, err := s.inboundEquivalentID(ctx, projectID, dedupeHash, messageID)
	if err != nil {
		return InboundMessage{}, false, fmt.Errorf("store inbound raw: unique violation without a matching duplicate key: %w", err)
	}
	m = inboundRawMessage(projectID, source, recipients, raw, sha, dedupeHash, messageID, pusherAPIKeyID, pusherIP)
	m.Status = "duplicate"
	m.DuplicateOf = &canonicalID
	if err := s.insertInboundRaw(ctx, &m); err == nil {
		return m, true, nil
	} else if isUniqueViolation(err) {
		if existing, exactErr := s.inboundExact(ctx, projectID, sha); exactErr == nil {
			return existing, true, nil
		}
		return InboundMessage{}, false, err
	} else {
		return InboundMessage{}, false, err
	}
}

func inboundRawMessage(projectID, source string, recipients []string, raw, sha, dedupeHash []byte, messageID *string, pusherAPIKeyID, pusherIP string) InboundMessage {
	m := InboundMessage{ID: id.New("in"), ProjectID: projectID, Status: "received", Source: source, EnvelopeRecipients: recipients,
		MessageID: messageID, SizeBytes: len(raw), SHA256: sha, DedupeHash: dedupeHash, Raw: raw}
	if pusherAPIKeyID != "" {
		m.PusherAPIKeyID = &pusherAPIKeyID
	}
	if pusherIP != "" {
		m.PusherIP = &pusherIP
	}
	return m
}

func (s *Store) insertInboundRaw(ctx context.Context, m *InboundMessage) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	err = tx.QueryRow(ctx, `
		INSERT INTO inbound_messages (id, project_id, status, source, envelope_recipients, message_id, size_bytes, sha256, dedupe_hash, duplicate_of, raw, pusher_api_key_id, pusher_ip)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		RETURNING received_at`, m.ID, m.ProjectID, m.Status, m.Source, m.EnvelopeRecipients, m.MessageID, m.SizeBytes, m.SHA256, m.DedupeHash, m.DuplicateOf, m.Raw, m.PusherAPIKeyID, m.PusherIP,
	).Scan(&m.ReceivedAt)
	if err != nil {
		return fmt.Errorf("store inbound raw: %w", err)
	}
	if _, err := insertEventTx(ctx, tx, m.ProjectID, "inbound.stored", "inbound", m.ID, map[string]any{
		"detail": "Raw message stored before the source was acknowledged",
		"source": m.Source,
	}); err != nil {
		return err
	}
	if m.DuplicateOf != nil {
		if _, err := insertEventTx(ctx, tx, m.ProjectID, "inbound.duplicate", "inbound", m.ID, map[string]any{
			"detail":       "Shifted copy stored; its end-to-end content matches an earlier inbound message",
			"source":       m.Source,
			"duplicate_of": *m.DuplicateOf,
		}); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit inbound raw: %w", err)
	}
	return nil
}

func (s *Store) inboundExact(ctx context.Context, projectID string, sha []byte) (InboundMessage, error) {
	m, err := scanInbound(s.db.QueryRow(ctx, `
		SELECT `+inboundColumns+` FROM inbound_messages
		WHERE project_id = $1 AND sha256 = $2
		ORDER BY received_at ASC, id ASC LIMIT 1`, projectID, sha))
	if errors.Is(err, pgx.ErrNoRows) {
		return InboundMessage{}, ErrNotFound
	}
	if err != nil {
		return InboundMessage{}, fmt.Errorf("read exact inbound duplicate: %w", err)
	}
	return m, nil
}

func (s *Store) inboundEquivalentID(ctx context.Context, projectID string, dedupeHash []byte, messageID *string) (string, error) {
	if messageID == nil || len(dedupeHash) == 0 {
		return "", ErrNotFound
	}
	var inboundID string
	err := s.db.QueryRow(ctx, `
		SELECT id FROM inbound_messages
		WHERE project_id = $1 AND message_id = $2 AND dedupe_hash = $3 AND duplicate_of IS NULL
		ORDER BY received_at ASC, id ASC LIMIT 1`, projectID, *messageID, dedupeHash).Scan(&inboundID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read inbound equivalent: %w", err)
	}
	return inboundID, nil
}

type InboundParsed struct {
	From         *string
	To           []string
	Cc           []string
	Subject      *string
	MessageID    *string
	InReplyTo    *string
	ReferenceIDs []string
	HeaderDate   *time.Time
	Headers      []map[string]string
	ParseError   *string
}

func normalizedParsed(parsed InboundParsed) InboundParsed {
	if parsed.To == nil {
		parsed.To = []string{}
	}
	if parsed.Cc == nil {
		parsed.Cc = []string{}
	}
	if parsed.ReferenceIDs == nil {
		parsed.ReferenceIDs = []string{}
	}
	return parsed
}

func replyReferenceCandidates(parsed InboundParsed) []string {
	values := []string{}
	if parsed.InReplyTo != nil {
		values = append(values, *parsed.InReplyTo)
	}
	values = append(values, parsed.ReferenceIDs...)
	return messageid.Extract(values...)
}

func findRepliedEmailTx(ctx context.Context, tx pgx.Tx, projectID string, parsed InboundParsed) (string, error) {
	candidates := replyReferenceCandidates(parsed)
	if len(candidates) == 0 {
		return "", nil
	}
	var emailID string
	err := tx.QueryRow(ctx, `
		SELECT e.id
		FROM unnest($2::text[]) WITH ORDINALITY AS candidate(message_id, ord)
		JOIN emails e ON e.project_id = $1 AND e.message_id = candidate.message_id
		ORDER BY candidate.ord
		LIMIT 1`, projectID, candidates).Scan(&emailID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("match inbound reply references: %w", err)
	}
	return emailID, nil
}

// ListInboundReplies returns distinct inbound messages linked to one outbound
// email, oldest first in conversation order.
func (s *Store) ListInboundReplies(ctx context.Context, projectID, emailID string) ([]InboundMessage, error) {
	rows, err := s.db.Query(ctx, `
		SELECT `+inboundColumns+` FROM inbound_messages
		WHERE project_id = $1 AND replied_email_id = $2
		ORDER BY received_at ASC, id ASC`, projectID, emailID)
	if err != nil {
		return nil, fmt.Errorf("list inbound replies: %w", err)
	}
	defer rows.Close()
	out := []InboundMessage{}
	for rows.Next() {
		m, err := scanInbound(rows)
		if err != nil {
			return nil, fmt.Errorf("scan inbound reply: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// CompleteInboundParse records the parse result after the raw commit. A parse
// failure never deletes or mutates the raw bytes.
func (s *Store) CompleteInboundParse(ctx context.Context, messageID string, parsed InboundParsed) error {
	parsed = normalizedParsed(parsed)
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
	var projectID, source, previous string
	var priorRepliedEmailID *string
	err = tx.QueryRow(ctx, `SELECT project_id, source, status, replied_email_id FROM inbound_messages WHERE id = $1 FOR UPDATE`, messageID).Scan(&projectID, &source, &previous, &priorRepliedEmailID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lock inbound parse: %w", err)
	}
	repliedEmailID := ""
	if parsed.ParseError == nil {
		repliedEmailID, err = findRepliedEmailTx(ctx, tx, projectID, parsed)
		if err != nil {
			return err
		}
	}
	var repliedValue any
	if repliedEmailID != "" {
		repliedValue = repliedEmailID
	}
	if _, err := tx.Exec(ctx, `
		UPDATE inbound_messages SET status = $2, mail_from = $3, mail_to = $4, mail_cc = $5, subject = $6, message_id = $7,
			in_reply_to = $8, reference_ids = $9, replied_email_id = $10, header_date = $11, headers = $12, parse_error = $13, processed_at = now()
		WHERE id = $1`,
		messageID, status, parsed.From, parsed.To, parsed.Cc, parsed.Subject, parsed.MessageID, parsed.InReplyTo, parsed.ReferenceIDs, repliedValue, parsed.HeaderDate, string(headersRaw), parsed.ParseError,
	); err != nil {
		return fmt.Errorf("complete inbound parse: %w", err)
	}
	if repliedEmailID != "" && (priorRepliedEmailID == nil || *priorRepliedEmailID != repliedEmailID) {
		data := map[string]any{"detail": "An inbound reply was linked to this outbound email", "inbound_id": messageID, "source": source}
		if parsed.From != nil {
			data["from"] = *parsed.From
		}
		ev, err := insertEventTx(ctx, tx, projectID, "email.replied", "email", repliedEmailID, data)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE emails SET last_event_at = $2 WHERE id = $1`, repliedEmailID, ev.CreatedAt); err != nil {
			return err
		}
	}
	if previous != status {
		typ := "inbound.received"
		detail := "Raw message stored and parsed"
		eventData := map[string]any{"detail": detail, "inbound_id": messageID, "source": source}
		if status == "failed" {
			typ = "inbound.failed"
			detail = "Raw message stored, but its headers could not be parsed"
			eventData["detail"] = detail
			eventData["response"] = *parsed.ParseError
		}
		if _, err := insertEventTx(ctx, tx, projectID, typ, "inbound", messageID, eventData); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// CompleteDuplicateParse records metadata on a stored duplicate copy without
// changing its duplicate status or firing the logical inbound.received event.
func (s *Store) CompleteDuplicateParse(ctx context.Context, messageID string, parsed InboundParsed) error {
	parsed = normalizedParsed(parsed)
	headersRaw, _ := json.Marshal(parsed.Headers)
	tag, err := s.db.Exec(ctx, `
		UPDATE inbound_messages SET mail_from = $2, mail_to = $3, mail_cc = $4, subject = $5, message_id = $6,
			in_reply_to = $7, reference_ids = $8, header_date = $9, headers = $10, parse_error = $11, processed_at = now()
		WHERE id = $1 AND status = 'duplicate'`,
		messageID, parsed.From, parsed.To, parsed.Cc, parsed.Subject, parsed.MessageID, parsed.InReplyTo, parsed.ReferenceIDs, parsed.HeaderDate, string(headersRaw), parsed.ParseError,
	)
	if err != nil {
		return fmt.Errorf("complete duplicate inbound parse: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) GetInbound(ctx context.Context, projectID, messageID string) (InboundMessage, error) {
	m, err := scanInbound(s.db.QueryRow(ctx, `SELECT `+inboundColumns+` FROM inbound_messages WHERE project_id = $1 AND id = $2`, projectID, messageID))
	if errors.Is(err, pgx.ErrNoRows) {
		return InboundMessage{}, ErrNotFound
	}
	if err != nil {
		return InboundMessage{}, fmt.Errorf("read inbound: %w", err)
	}
	if m.PusherAPIKeyID != nil {
		var keyName string
		err = s.db.QueryRow(ctx, `SELECT name FROM api_keys WHERE project_id = $1 AND id = $2`, projectID, *m.PusherAPIKeyID).Scan(&keyName)
		if err == nil {
			m.PusherAPIKeyName = &keyName
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return InboundMessage{}, fmt.Errorf("read pusher api key name: %w", err)
		}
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

func (s *Store) ListInbound(ctx context.Context, projectID, status, q, cursor string, limit int) ([]InboundMessage, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{projectID}
	where := "project_id = $1"
	if status != "" {
		args = append(args, status)
		where += fmt.Sprintf(" AND status = $%d", len(args))
	}
	if q != "" {
		args = append(args, likeContains(q))
		n := len(args)
		where += fmt.Sprintf(` AND (mail_from ILIKE $%d OR subject ILIKE $%d OR message_id ILIKE $%d OR id ILIKE $%d
			OR envelope_recipients::text ILIKE $%d OR mail_to::text ILIKE $%d OR mail_cc::text ILIKE $%d)`,
			n, n, n, n, n, n, n)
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
