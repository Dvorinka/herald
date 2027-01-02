package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
)

// SMS inbound keyword processing (the single place it happens — both the
// Android gateway and the Twilio webhook go through RecordSMSInbound).
//
// Rule: trim the body, casefold, take the FIRST whitespace-separated token,
// strip surrounding punctuation from that token, and match it exactly
// against the opt-out / opt-in sets. "STOP" and "stop." opt out;
// "please STOP calling" does not (the keyword is not the first token) —
// this mirrors carrier first-word conventions and keeps ordinary sentences
// that merely mention a keyword from suppressing a number.
var smsOptOutKeywords = map[string]bool{
	"STOP": true, "STOPALL": true, "UNSUBSCRIBE": true,
	"CANCEL": true, "END": true, "QUIT": true,
}

var smsOptInKeywords = map[string]bool{
	"START": true, "UNSTOP": true, "YES": true, "SUBSCRIBE": true,
}

// SMSKeywordFor returns the normalized matched keyword for a body and its
// action: "opt_out", "opt_in", or "ignored" with an empty keyword. The
// keyword returned is upper case (the normalized form), or "".
func SMSKeywordFor(body string) (keyword, action string) {
	fields := strings.Fields(strings.TrimSpace(body))
	if len(fields) == 0 {
		return "", "ignored"
	}
	token := strings.TrimFunc(fields[0], func(r rune) bool {
		return unicode.IsPunct(r) || unicode.IsSpace(r)
	})
	token = strings.ToUpper(token)
	if smsOptOutKeywords[token] {
		return token, "opt_out"
	}
	if smsOptInKeywords[token] {
		return token, "opt_in"
	}
	return "", "ignored"
}

// SMSInboundMessage is one received SMS. Keyword is nil when no keyword
// matched; Action is opt_out | opt_in | ignored (see SMSKeywordFor).
// SenderID is nil after the sender row was deleted (SET NULL) or when the
// receiving sender is unknown; SuppressionID names the suppression an
// opt-out created/reactivated (plain reference, survives its deletion).
type SMSInboundMessage struct {
	ID                string
	ProjectID         string
	SenderID          *string
	FromNumber        string
	ToNumber          *string
	Body              string
	MediaURLs         []string
	Keyword           *string
	Action            string
	SuppressionID     *string
	ProviderMessageID *string
	ReceivedAt        time.Time
	CreatedAt         time.Time
}

const smsInboundColumns = `id, project_id, sender_id, from_number, to_number, body, media_urls, keyword,
	action, suppression_id, provider_message_id, received_at, created_at`

func scanSMSInbound(row pgx.Row) (SMSInboundMessage, error) {
	var m SMSInboundMessage
	err := row.Scan(&m.ID, &m.ProjectID, &m.SenderID, &m.FromNumber, &m.ToNumber, &m.Body, &m.MediaURLs,
		&m.Keyword, &m.Action, &m.SuppressionID, &m.ProviderMessageID, &m.ReceivedAt, &m.CreatedAt)
	if m.MediaURLs == nil {
		m.MediaURLs = []string{}
	}
	return m, err
}

// RecordSMSInboundInput is one received SMS plus its receiving sender
// (resolved by the caller: device token for android, path id for Twilio).
// FromNumber must already be normalized by the caller when it can be
// (E.164); the store keeps the string as given.
type RecordSMSInboundInput struct {
	ProjectID         string
	SenderID          *string
	FromNumber        string
	ToNumber          *string
	Body              string
	MediaURLs         []string
	ProviderMessageID *string
	ReceivedAt        time.Time // zero means now()
}

// RecordSMSInbound persists one inbound SMS and applies its keyword effect
// in the same transaction, so an opt-out suppression exists before the
// caller answers 2xx (a following send to that number is suppressed):
//
//   - opt_out: create the type='sms' suppression for FromNumber, or update
//     (reactivate) the existing sms suppression's reason/notes. Reason is
//     "sms opt-out keyword <KW>"; notes name the keyword and sender.
//   - opt_in: delete the type='sms' suppression for FromNumber if present.
//   - ignored: stored only.
//
// Events are system-actor events (insertEventTx): sms.received is always
// emitted on subject type sms_inbound, and opt_out/opt_in additionally emit
// sms.opted_out / sms.opted_in in the same transaction. The suppression
// change itself carries no separate event or audit row — the event on the
// inbound row is the audit record, and the suppression row's notes point
// back at the keyword and sender.
func (s *Store) RecordSMSInbound(ctx context.Context, in RecordSMSInboundInput) (SMSInboundMessage, error) {
	keyword, action := SMSKeywordFor(in.Body)
	receivedAt := in.ReceivedAt
	if receivedAt.IsZero() {
		receivedAt = time.Now()
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SMSInboundMessage{}, fmt.Errorf("begin record sms inbound: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var suppressionID *string
	switch action {
	case "opt_out":
		var existingID, existingType string
		err := tx.QueryRow(ctx, `
			SELECT id, type FROM suppressions
			WHERE project_id = $1 AND address IS NOT NULL AND lower(address) = lower($2)`,
			in.ProjectID, in.FromNumber).Scan(&existingID, &existingType)
		reason := "sms opt-out keyword " + keyword
		notes := "keyword " + keyword
		if in.SenderID != nil {
			notes += ", sender " + *in.SenderID
		}
		if err == nil && existingType == "sms" {
			// Reactivate: refresh reason/notes on the existing row (the
			// address unique index leaves no room for a second row).
			if _, err := tx.Exec(ctx, `
				UPDATE suppressions SET reason = $2, notes = $3 WHERE id = $1`,
				existingID, reason, notes); err != nil {
				return SMSInboundMessage{}, fmt.Errorf("reactivate sms suppression: %w", err)
			}
			suppressionID = &existingID
		} else if err == nil {
			// An existing non-sms suppression owns this address string
			// (the unique index): reuse its id rather than failing the
			// inbound insert. SMS sends match on type='sms', so this can
			// only happen for a non-E.164 originator colliding with an
			// unrelated address.
			suppressionID = &existingID
		} else if errors.Is(err, pgx.ErrNoRows) {
			newID := id.New("sup")
			if _, err := tx.Exec(ctx, `
				INSERT INTO suppressions (id, project_id, type, address, reason, notes)
				VALUES ($1, $2, 'sms', $3, $4, $5)`,
				newID, in.ProjectID, in.FromNumber, reason, notes); err != nil {
				return SMSInboundMessage{}, fmt.Errorf("create sms opt-out suppression: %w", err)
			}
			suppressionID = &newID
		} else {
			return SMSInboundMessage{}, fmt.Errorf("read sms suppression: %w", err)
		}
	case "opt_in":
		if _, err := tx.Exec(ctx, `
			DELETE FROM suppressions
			WHERE project_id = $1 AND type = 'sms' AND address IS NOT NULL AND lower(address) = lower($2)`,
			in.ProjectID, in.FromNumber); err != nil {
			return SMSInboundMessage{}, fmt.Errorf("remove sms suppression: %w", err)
		}
	}

	var keywordPtr *string
	if keyword != "" {
		keywordPtr = &keyword
	}
	m := SMSInboundMessage{
		ID: id.New("smsin"), ProjectID: in.ProjectID, SenderID: in.SenderID,
		FromNumber: in.FromNumber, ToNumber: in.ToNumber, Body: in.Body, MediaURLs: in.MediaURLs,
		Keyword: keywordPtr, Action: action, SuppressionID: suppressionID,
		ProviderMessageID: in.ProviderMessageID, ReceivedAt: receivedAt,
	}
	if m.MediaURLs == nil {
		m.MediaURLs = []string{}
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO sms_inbound_messages (id, project_id, sender_id, from_number, to_number, body, media_urls,
			keyword, action, suppression_id, provider_message_id, received_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		RETURNING created_at`, m.ID, m.ProjectID, m.SenderID, m.FromNumber, m.ToNumber, m.Body, m.MediaURLs,
		m.Keyword, m.Action, m.SuppressionID, m.ProviderMessageID, m.ReceivedAt).Scan(&m.CreatedAt)
	if err != nil {
		return SMSInboundMessage{}, fmt.Errorf("insert sms inbound message: %w", err)
	}

	receivedData := map[string]any{
		"from_number": m.FromNumber, "body": m.Body, "action": action,
	}
	if m.ToNumber != nil {
		receivedData["to_number"] = *m.ToNumber
	}
	if keyword != "" {
		receivedData["keyword"] = keyword
	}
	if in.SenderID != nil {
		receivedData["sender_id"] = *in.SenderID
	}
	if suppressionID != nil {
		receivedData["suppression_id"] = *suppressionID
	}
	if m.ProviderMessageID != nil {
		receivedData["provider_message_id"] = *m.ProviderMessageID
	}
	if len(m.MediaURLs) > 0 {
		receivedData["media_urls"] = m.MediaURLs
	}
	if _, err := insertEventTx(ctx, tx, in.ProjectID, "sms.received", "sms_inbound", m.ID, receivedData); err != nil {
		return SMSInboundMessage{}, err
	}

	if action == "opt_out" || action == "opt_in" {
		typ := "sms.opted_out"
		if action == "opt_in" {
			typ = "sms.opted_in"
		}
		data := map[string]any{
			"from_number": m.FromNumber, "keyword": keyword, "action": action,
		}
		if in.SenderID != nil {
			data["sender_id"] = *in.SenderID
		}
		if suppressionID != nil {
			data["suppression_id"] = *suppressionID
		}
		if m.ProviderMessageID != nil {
			data["provider_message_id"] = *m.ProviderMessageID
		}
		if _, err := insertEventTx(ctx, tx, in.ProjectID, typ, "sms_inbound", m.ID, data); err != nil {
			return SMSInboundMessage{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return SMSInboundMessage{}, fmt.Errorf("commit record sms inbound: %w", err)
	}
	return m, nil
}

// SMSSenderByID resolves a sender by id alone (the Twilio webhook names
// its sender in the path, outside any project/auth context).
func (s *Store) SMSSenderByID(ctx context.Context, senderID string) (SMSSender, error) {
	snd, err := scanSMSSender(s.db.QueryRow(ctx, `SELECT `+smsSenderColumns+` FROM sms_senders WHERE id = $1`, senderID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SMSSender{}, ErrNotFound
	}
	if err != nil {
		return SMSSender{}, fmt.Errorf("read sms sender by id: %w", err)
	}
	return snd, err
}

func (s *Store) GetSMSInbound(ctx context.Context, projectID, messageID string) (SMSInboundMessage, error) {
	m, err := scanSMSInbound(s.db.QueryRow(ctx, `SELECT `+smsInboundColumns+` FROM sms_inbound_messages WHERE project_id = $1 AND id = $2`, projectID, messageID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SMSInboundMessage{}, ErrNotFound
	}
	if err != nil {
		return SMSInboundMessage{}, fmt.Errorf("read sms inbound message: %w", err)
	}
	return m, err
}

// SMSInboundFilter carries the list filters (sender_id, from_number, action).
type SMSInboundFilter struct {
	SenderID   string
	FromNumber string
	Action     string
	// Q is a case-insensitive substring match over the number, body and
	// sender name.
	Q string
}

func (s *Store) ListSMSInbound(ctx context.Context, projectID string, f SMSInboundFilter, cursor string, limit int) ([]SMSInboundMessage, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{projectID}
	where := "project_id = $1"
	if f.SenderID != "" {
		args = append(args, f.SenderID)
		where += fmt.Sprintf(" AND sender_id = $%d", len(args))
	}
	if f.FromNumber != "" {
		args = append(args, f.FromNumber)
		where += fmt.Sprintf(" AND from_number = $%d", len(args))
	}
	if f.Action != "" {
		args = append(args, f.Action)
		where += fmt.Sprintf(" AND action = $%d", len(args))
	}
	if f.Q != "" {
		args = append(args, likeContains(f.Q))
		n := len(args)
		digits := DigitsOnly(f.Q)
		if len(digits) >= 3 {
			args = append(args, "%"+digits+"%")
			d := len(args)
			where += fmt.Sprintf(` AND (from_number ILIKE $%d OR regexp_replace(from_number, '[^0-9]', '', 'g') LIKE $%d OR body ILIKE $%d OR EXISTS (
				SELECT 1 FROM sms_senders s WHERE s.id = sms_inbound_messages.sender_id AND s.project_id = $1 AND s.name ILIKE $%d))`, n, d, n, n)
		} else {
			where += fmt.Sprintf(` AND (from_number ILIKE $%d OR body ILIKE $%d OR EXISTS (
				SELECT 1 FROM sms_senders s WHERE s.id = sms_inbound_messages.sender_id AND s.project_id = $1 AND s.name ILIKE $%d))`, n, n, n)
		}
	}
	if cursor != "" {
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sms_inbound_messages WHERE project_id = $1 AND id = $2)`, projectID, cursor).Scan(&exists); err != nil {
			return nil, "", err
		}
		if !exists {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, cursor)
		where += fmt.Sprintf(" AND id < $%d", len(args))
	}
	args = append(args, limit+1)
	q := `SELECT ` + smsInboundColumns + ` FROM sms_inbound_messages WHERE ` + where + fmt.Sprintf(` ORDER BY id DESC LIMIT $%d`, len(args))
	rows, err := s.db.Query(ctx, q, args...)
	if err != nil {
		return nil, "", fmt.Errorf("list sms inbound messages: %w", err)
	}
	defer rows.Close()
	var out []SMSInboundMessage
	for rows.Next() {
		m, err := scanSMSInbound(rows)
		if err != nil {
			return nil, "", fmt.Errorf("scan sms inbound message: %w", err)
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
