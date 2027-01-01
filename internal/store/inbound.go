package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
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
	BlobKey            *string // object-store key when Raw is in object storage; never exposed by the API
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
	// RouteRuleID is the inbound routing rule that matched at ingest
	// (null when no enabled rule matched); detail reads surface it.
	RouteRuleID *string
	// RawRetentionDays is the project's inbound retention window at read
	// time and RawPresent reports whether the raw MIME is still stored (the
	// sweeper nulls it). Detail reads only.
	RawRetentionDays int
	RawPresent       bool
}

const inboundColumns = `id, project_id, status, source, envelope_recipients, mail_from, mail_to, mail_cc, subject, message_id,
	in_reply_to, reference_ids, replied_email_id, header_date, headers, size_bytes, sha256, dedupe_hash, duplicate_of, parse_error, received_at, processed_at, blob_key,
	pusher_api_key_id, pusher_ip, route_rule_id`

func scanInbound(row pgx.Row) (InboundMessage, error) {
	var m InboundMessage
	var headersRaw []byte
	err := row.Scan(&m.ID, &m.ProjectID, &m.Status, &m.Source, &m.EnvelopeRecipients, &m.From, &m.To, &m.Cc, &m.Subject,
		&m.MessageID, &m.InReplyTo, &m.ReferenceIDs, &m.RepliedEmailID, &m.HeaderDate, &headersRaw, &m.SizeBytes, &m.SHA256, &m.DedupeHash, &m.DuplicateOf, &m.ParseError, &m.ReceivedAt, &m.ProcessedAt, &m.BlobKey,
		&m.PusherAPIKeyID, &m.PusherIP, &m.RouteRuleID)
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
	return s.StoreInboundRawRouted(ctx, projectID, source, recipients, raw, sha, dedupeHash, messageID, pusherAPIKeyID, pusherIP, nil)
}

// StoreInboundRawRouted is StoreInboundRaw with the routing rule the
// caller already matched for this message (nil for no match). The rule
// narrows the inbound.stored/duplicate webhook fan-out exactly as
// CompleteInboundParse narrows inbound.received, and stamps
// route_rule_id on the new row. The parse-completion evaluation stays
// authoritative for the received event and the final status.
func (s *Store) StoreInboundRawRouted(ctx context.Context, projectID, source string, recipients []string, raw []byte, sha, dedupeHash []byte, messageID *string, pusherAPIKeyID, pusherIP string, route *InboundRoute) (InboundMessage, bool, error) {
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
	if route != nil {
		m.RouteRuleID = &route.ID
	}
	if duplicateOf != "" {
		m.Status = "duplicate"
		m.DuplicateOf = &duplicateOf
	}
	if err := s.insertInboundRaw(ctx, &m, route); err == nil {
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
	if route != nil {
		m.RouteRuleID = &route.ID
	}
	m.Status = "duplicate"
	m.DuplicateOf = &canonicalID
	if err := s.insertInboundRaw(ctx, &m, route); err == nil {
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

// inboundBlobKey is the object key for one inbound raw body.
func inboundBlobKey(projectID, inboundID string) string {
	return "inbound/" + projectID + "/" + inboundID
}

// routeFanout narrows an event's webhook fan-out for a matched rule:
// store/drop/forward suppress it, webhook restricts it to the rule's
// endpoint. Forward suppresses like store: the message is stored and
// re-sent as outbound mail instead of being webhooked.
func routeFanout(route *InboundRoute) (onlyEndpoint string, suppress bool) {
	if route == nil {
		return "", false
	}
	switch route.Action {
	case "store", "drop", "forward":
		return "", true
	case "webhook":
		return route.ActionConfig.EndpointID, false
	}
	return "", false
}

func (s *Store) insertInboundRaw(ctx context.Context, m *InboundMessage, route *InboundRoute) error {
	// Object storage mode: the object lands before the row commits, exactly
	// like the bytea write did, so the source is still acknowledged only
	// after the bytes are durable. A failed insert deletes the object again.
	payload := m.Raw
	if enc, err := s.shouldEncryptBodies(ctx, m.ProjectID); err != nil {
		return err
	} else if enc {
		payload, err = s.sealBodyBytes(m.ProjectID, "inbound_raw", m.Raw)
		if err != nil {
			return err
		}
	}
	var rawParam any = payload
	if s.blobs != nil {
		key := inboundBlobKey(m.ProjectID, m.ID)
		if err := s.blobs.Put(ctx, key, payload); err != nil {
			return fmt.Errorf("store inbound raw object: %w", err)
		}
		committed := false
		defer func() {
			if !committed {
				_ = s.blobs.Delete(context.WithoutCancel(ctx), key)
			}
		}()
		m.BlobKey = &key
		rawParam = nil
		return s.insertInboundRawRow(ctx, m, rawParam, &committed, route)
	}
	committed := true
	return s.insertInboundRawRow(ctx, m, rawParam, &committed, route)
}

func (s *Store) insertInboundRawRow(ctx context.Context, m *InboundMessage, rawParam any, committed *bool, route *InboundRoute) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	err = tx.QueryRow(ctx, `
		INSERT INTO inbound_messages (id, project_id, status, source, envelope_recipients, message_id, size_bytes, sha256, dedupe_hash, duplicate_of, raw, blob_key, pusher_api_key_id, pusher_ip, route_rule_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		RETURNING received_at`, m.ID, m.ProjectID, m.Status, m.Source, m.EnvelopeRecipients, m.MessageID, m.SizeBytes, m.SHA256, m.DedupeHash, m.DuplicateOf, rawParam, m.BlobKey, m.PusherAPIKeyID, m.PusherIP, m.RouteRuleID,
	).Scan(&m.ReceivedAt)
	if err != nil {
		return fmt.Errorf("store inbound raw: %w", err)
	}
	onlyEndpoint, suppress := routeFanout(route)
	storedData := map[string]any{
		"detail": "Raw message stored before the source was acknowledged",
		"source": m.Source,
	}
	if route != nil {
		storedData["route_rule_id"] = route.ID
	}
	if _, err := insertEventRoutedTx(ctx, tx, m.ProjectID, "inbound.stored", "inbound", m.ID, storedData, EventActor{}, onlyEndpoint, suppress); err != nil {
		return err
	}
	if m.DuplicateOf != nil {
		dupData := map[string]any{
			"detail":       "Shifted copy stored; its end-to-end content matches an earlier inbound message",
			"source":       m.Source,
			"duplicate_of": *m.DuplicateOf,
		}
		if route != nil {
			dupData["route_rule_id"] = route.ID
		}
		if _, err := insertEventRoutedTx(ctx, tx, m.ProjectID, "inbound.duplicate", "inbound", m.ID, dupData, EventActor{}, onlyEndpoint, suppress); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit inbound raw: %w", err)
	}
	*committed = true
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
// failure never deletes or mutates the raw bytes. On a clean parse the
// project's routing rules evaluate here (first match wins): a drop match
// lands status dropped with no inbound.received event, a store match
// emits the event with no webhook fan-out, and a webhook match emits it
// to the rule's endpoint only. Reprocessing re-evaluates against the
// current rules.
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
	var envelope []string
	var priorRepliedEmailID *string
	err = tx.QueryRow(ctx, `SELECT project_id, source, status, envelope_recipients, replied_email_id FROM inbound_messages WHERE id = $1 FOR UPDATE`, messageID).Scan(&projectID, &source, &previous, &envelope, &priorRepliedEmailID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lock inbound parse: %w", err)
	}
	route, err := matchInboundRouteTx(ctx, tx, projectID, envelope, parsed)
	if err != nil {
		return err
	}
	var routeRuleID any
	if route != nil {
		routeRuleID = route.ID
		if route.Action == "drop" {
			status = "dropped"
		}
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
			in_reply_to = $8, reference_ids = $9, replied_email_id = $10, header_date = $11, headers = $12, parse_error = $13, processed_at = now(), route_rule_id = $14
		WHERE id = $1`,
		messageID, status, parsed.From, parsed.To, parsed.Cc, parsed.Subject, parsed.MessageID, parsed.InReplyTo, parsed.ReferenceIDs, repliedValue, parsed.HeaderDate, string(headersRaw), parsed.ParseError, routeRuleID,
	); err != nil {
		return fmt.Errorf("complete inbound parse: %w", err)
	}
	if status != "dropped" && repliedEmailID != "" && (priorRepliedEmailID == nil || *priorRepliedEmailID != repliedEmailID) {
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
	if status != "dropped" && previous != status {
		typ := "inbound.received"
		detail := "Raw message stored and parsed"
		eventData := map[string]any{"detail": detail, "inbound_id": messageID, "source": source}
		if status == "failed" {
			typ = "inbound.failed"
			detail = "Raw message stored, but its headers could not be parsed"
			eventData["detail"] = detail
			eventData["response"] = *parsed.ParseError
		}
		if route != nil {
			eventData["route_rule_id"] = route.ID
		}
		onlyEndpoint, suppress := routeFanout(route)
		if _, err := insertEventRoutedTx(ctx, tx, projectID, typ, "inbound", messageID, eventData, EventActor{}, onlyEndpoint, suppress); err != nil {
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
	retention, err := s.GetRetention(ctx, projectID)
	if err != nil {
		return InboundMessage{}, fmt.Errorf("read retention: %w", err)
	}
	m.RawRetentionDays = retention.InboundDays
	if err := s.db.QueryRow(ctx, `SELECT raw IS NOT NULL OR blob_key IS NOT NULL FROM inbound_messages WHERE project_id = $1 AND id = $2`, projectID, messageID).Scan(&m.RawPresent); err != nil {
		return InboundMessage{}, fmt.Errorf("read raw presence: %w", err)
	}
	return m, nil
}

// ErrRawExpired reports a message whose raw body the retention sweeper nulled.
var ErrRawExpired = errors.New("raw expired")

func (s *Store) GetInboundRaw(ctx context.Context, projectID, messageID string) ([]byte, error) {
	var raw []byte
	var blobKey *string
	var sha []byte
	err := s.db.QueryRow(ctx, `SELECT raw, blob_key, sha256 FROM inbound_messages WHERE project_id = $1 AND id = $2`, projectID, messageID).Scan(&raw, &blobKey, &sha)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read inbound raw: %w", err)
	}
	if blobKey != nil {
		if s.blobs == nil {
			return nil, ErrBlobUnavailable
		}
		data, err := s.blobs.Get(ctx, *blobKey)
		if err != nil {
			return nil, fmt.Errorf("read inbound raw object: %w", err)
		}
		data, err = s.openBodyBytes(projectID, "inbound_raw", data)
		if err != nil {
			return nil, fmt.Errorf("read inbound raw object: %w", err)
		}
		sum := sha256.Sum256(data)
		if !bytes.Equal(sum[:], sha) {
			return nil, fmt.Errorf("read inbound raw object: sha256 mismatch for %s", *blobKey)
		}
		return data, nil
	}
	if raw == nil {
		return nil, ErrRawExpired
	}
	return s.openBodyBytes(projectID, "inbound_raw", raw)
}

// InboundFilter carries the exact inbound-list filters plus the free-text q.
type InboundFilter struct {
	Status  string
	From    string
	To      string
	Domain  string
	Subject string
	Q       string
	After   *time.Time
	Before  *time.Time
	Cursor  string
	Limit   int
}

// ListInboundForReprocess returns up to limit oldest messages with the given
// status plus the total number matching the filter in this project, so a
// capped bulk reprocess can report how much is left for the next call.
func (s *Store) ListInboundForReprocess(ctx context.Context, projectID, status string, limit int) ([]InboundMessage, int, error) {
	var matched int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM inbound_messages WHERE project_id = $1 AND status = $2 AND (raw IS NOT NULL OR blob_key IS NOT NULL)`, projectID, status).Scan(&matched); err != nil {
		return nil, 0, fmt.Errorf("count inbound for reprocess: %w", err)
	}
	rows, err := s.db.Query(ctx, `SELECT `+inboundColumns+` FROM inbound_messages
		WHERE project_id = $1 AND status = $2 AND (raw IS NOT NULL OR blob_key IS NOT NULL) ORDER BY received_at ASC, id ASC LIMIT $3`, projectID, status, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("list inbound for reprocess: %w", err)
	}
	defer rows.Close()
	out := []InboundMessage{}
	for rows.Next() {
		m, err := scanInbound(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan inbound for reprocess: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list inbound for reprocess: %w", err)
	}
	return out, matched, nil
}

// inboundMailbox extracts the mailbox from a stored From value, anchored
// at the end so a display name containing "<...>" text cannot win over
// the real address (the same rule as the email list's senderMailbox).
const inboundMailbox = `coalesce(nullif(substring(mail_from from '<([^<>]+)>[[:space:]]*$'), ''), mail_from)`

// inboundStatuses lists every status the inbound_messages CHECK
// constraint allows (the inbound-routes migration widened it last).
// CountInboundByStatus probes one capped count per entry on the
// unfiltered path; a migration that adds a status must add it here too.
var inboundStatuses = []string{"received", "parsed", "failed", "duplicate", "dropped"}

// inboundQUnion is emailQUnion's inbound twin: it reports whether the
// trigram candidate UNION beats the legacy OR predicate for this q,
// decided by the same capped per-branch probe. Both shapes return
// exactly the legacy matches; the probe only chooses the access path.
func (s *Store) inboundQUnion(ctx context.Context, projectID, q string) bool {
	if qFallsBackToScan(q) {
		return false
	}
	pattern := likeContains(q)
	// The array branches go through inbound_array_text, the IMMUTABLE
	// col::text wrapper the trigram indexes are built on; the legacy
	// predicate keeps the bare cast.
	cols := []string{"mail_from", "subject", "message_id", "id",
		"inbound_array_text(envelope_recipients)", "inbound_array_text(mail_to)", "inbound_array_text(mail_cc)"}
	var sb strings.Builder
	sb.WriteString("SELECT ")
	for i, col := range cols {
		if i > 0 {
			sb.WriteString(", ")
		}
		fmt.Fprintf(&sb, "(SELECT count(*) FROM (SELECT 1 FROM inbound_messages WHERE project_id = $1 AND %s ILIKE $2 LIMIT %d) t)", col, StatusCountCap)
	}
	var counts [7]int64
	err := s.db.QueryRow(ctx, sb.String(), projectID, pattern).Scan(
		&counts[0], &counts[1], &counts[2], &counts[3], &counts[4], &counts[5], &counts[6])
	if err != nil {
		return false // the real query below surfaces any database error
	}
	for _, c := range counts {
		if c >= StatusCountCap {
			return false
		}
	}
	return true
}

// inboundListWhere builds the shared inbound list filter clause;
// includeStatus=false serves the facet counts, which respect every filter
// except status itself. unionQ selects the trigram candidate-UNION q
// shape; its branches reference $1 because project is always the first
// arg.
func inboundListWhere(projectID string, filter InboundFilter, includeStatus, unionQ bool) (string, []any) {
	args := []any{projectID}
	where := "project_id = $1"
	if includeStatus && filter.Status != "" {
		args = append(args, filter.Status)
		where += fmt.Sprintf(" AND status = $%d", len(args))
	}
	if filter.Q != "" {
		args = append(args, likeContains(filter.Q))
		n := len(args)
		if unionQ {
			where += fmt.Sprintf(` AND id IN (
				SELECT id FROM inbound_messages WHERE project_id = $1 AND mail_from ILIKE $%d
				UNION SELECT id FROM inbound_messages WHERE project_id = $1 AND subject ILIKE $%d
				UNION SELECT id FROM inbound_messages WHERE project_id = $1 AND message_id ILIKE $%d
				UNION SELECT id FROM inbound_messages WHERE project_id = $1 AND id ILIKE $%d
				UNION SELECT id FROM inbound_messages WHERE project_id = $1 AND inbound_array_text(envelope_recipients) ILIKE $%d
				UNION SELECT id FROM inbound_messages WHERE project_id = $1 AND inbound_array_text(mail_to) ILIKE $%d
				UNION SELECT id FROM inbound_messages WHERE project_id = $1 AND inbound_array_text(mail_cc) ILIKE $%d
			)`, n, n, n, n, n, n, n)
		} else {
			where += fmt.Sprintf(` AND (mail_from ILIKE $%d OR subject ILIKE $%d OR message_id ILIKE $%d OR id ILIKE $%d
				OR envelope_recipients::text ILIKE $%d OR mail_to::text ILIKE $%d OR mail_cc::text ILIKE $%d)`,
				n, n, n, n, n, n, n)
		}
	}
	if filter.Subject != "" {
		args = append(args, "%"+filter.Subject+"%")
		where += fmt.Sprintf(" AND subject ILIKE $%d", len(args))
	}
	if filter.After != nil {
		args = append(args, *filter.After)
		where += fmt.Sprintf(" AND received_at >= $%d", len(args))
	}
	if filter.Before != nil {
		args = append(args, *filter.Before)
		where += fmt.Sprintf(" AND received_at < $%d", len(args))
	}
	if filter.From != "" {
		args = append(args, filter.From)
		where += fmt.Sprintf(" AND lower(%s) = lower($%d::text)", inboundMailbox, len(args))
	}
	if filter.To != "" {
		args = append(args, filter.To)
		n := len(args)
		where += fmt.Sprintf(` AND (EXISTS (SELECT 1 FROM unnest(mail_to) a WHERE lower(a) = lower($%d::text)) OR EXISTS (SELECT 1 FROM unnest(envelope_recipients) a WHERE lower(a) = lower($%d::text)))`, n, n)
	}
	if filter.Domain != "" {
		args = append(args, filter.Domain)
		where += fmt.Sprintf(" AND lower(substring(%s from '@([^@]+)$')) = lower($%d::text)", inboundMailbox, len(args))
	}
	return where, args
}

func (s *Store) ListInbound(ctx context.Context, projectID string, filter InboundFilter) ([]InboundMessage, string, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	unionQ := filter.Q != "" && s.inboundQUnion(ctx, projectID, filter.Q)
	where, args := inboundListWhere(projectID, filter, true, unionQ)
	if filter.Cursor != "" {
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM inbound_messages WHERE project_id = $1 AND id = $2)`, projectID, filter.Cursor).Scan(&exists); err != nil {
			return nil, "", err
		}
		if !exists {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, filter.Cursor)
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

// CountInboundByStatus totals inbound messages per status under the same
// filters as ListInbound except status itself, so facet counts stay stable
// while the status facet is toggled. Counts cap at StatusCountCap.
func (s *Store) CountInboundByStatus(ctx context.Context, projectID string, filter InboundFilter) (map[string]int, error) {
	if filter.Q == "" && filter.Subject == "" && filter.After == nil && filter.Before == nil &&
		filter.From == "" && filter.To == "" && filter.Domain == "" {
		// Unfiltered facet: one capped index-only probe per status over
		// the covering (project_id, status) index, O(statuses x cap) at
		// any table size (see CountEmailsByStatus).
		return s.countInboundByStatusCapped(ctx, projectID)
	}
	unionQ := filter.Q != "" && s.inboundQUnion(ctx, projectID, filter.Q)
	where, args := inboundListWhere(projectID, filter, false, unionQ)
	rows, err := s.db.Query(ctx, fmt.Sprintf(
		`SELECT status, LEAST(COUNT(*), %d) FROM inbound_messages WHERE %s GROUP BY status`, StatusCountCap, where), args...)
	if err != nil {
		return nil, fmt.Errorf("count inbound by status: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return nil, fmt.Errorf("scan inbound status count: %w", err)
		}
		out[status] = count
	}
	return out, rows.Err()
}

// countInboundByStatusCapped is the unfiltered inbound facet: one capped
// count per status (inboundStatuses) through the covering index.
// Zero-count statuses are omitted, matching GROUP BY.
func (s *Store) countInboundByStatusCapped(ctx context.Context, projectID string) (map[string]int, error) {
	args := []any{projectID}
	var sb strings.Builder
	for i, status := range inboundStatuses {
		args = append(args, status)
		if i > 0 {
			sb.WriteString("\nUNION ALL ")
		}
		fmt.Fprintf(&sb, "SELECT $%d::text AS status, count(*) AS count FROM (SELECT 1 FROM inbound_messages WHERE project_id = $1 AND status = $%d LIMIT %d) capped", len(args), len(args), StatusCountCap)
	}
	rows, err := s.db.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("count inbound by status: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var status string
		var count int64
		if err := rows.Scan(&status, &count); err != nil {
			return nil, fmt.Errorf("scan inbound status count: %w", err)
		}
		if count > 0 {
			out[status] = int(count)
		}
	}
	return out, rows.Err()
}

// ListInboundOldest returns up to limit messages in the given status,
// oldest first, for bulk reprocessing sweeps.
func (s *Store) ListInboundOldest(ctx context.Context, projectID, status, after string, limit int) ([]InboundMessage, error) {
	if limit <= 0 || limit > 101 {
		limit = 100
	}
	args := []any{projectID}
	where := "project_id = $1"
	if status != "" {
		args = append(args, status)
		where += fmt.Sprintf(" AND status = $%d", len(args))
	}
	if after != "" {
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM inbound_messages WHERE project_id = $1 AND id = $2)`, projectID, after).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			return nil, ErrInvalidCursor
		}
		args = append(args, after)
		where += fmt.Sprintf(" AND id > $%d", len(args))
	}
	args = append(args, limit)
	rows, err := s.db.Query(ctx, `SELECT `+inboundColumns+` FROM inbound_messages WHERE `+where+`
		ORDER BY id ASC LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, fmt.Errorf("list inbound oldest: %w", err)
	}
	defer rows.Close()
	var out []InboundMessage
	for rows.Next() {
		m, err := scanInbound(rows)
		if err != nil {
			return nil, fmt.Errorf("scan inbound: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
