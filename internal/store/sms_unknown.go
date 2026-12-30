package store

import (
	"context"
	"fmt"
	"time"
)

type staleSMS struct {
	id, projectID, to, senderID, providerMessageID string
}

// MarkStaleSMSDeliveryUnknown emits one sms.delivery_unknown event for every
// message still in status=sent after olderThan (status itself stays sent, as
// Twilio documents for messages with no delivery receipt). Existing events
// make repeated passes idempotent.
func (s *Store) MarkStaleSMSDeliveryUnknown(ctx context.Context, olderThan time.Duration) (int, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin mark sms delivery unknown: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `
		SELECT m.id, m.project_id, m.to_number, COALESCE(m.sender_id, ''), COALESCE(m.provider_message_id, '')
		FROM sms_messages m
		WHERE m.status = 'sent' AND m.sent_at IS NOT NULL
		  AND m.sent_at < now() - ($1 * interval '1 second')
		  AND NOT EXISTS (
			SELECT 1 FROM events e WHERE e.project_id = m.project_id AND e.subject_id = m.id AND e.type = 'sms.delivery_unknown'
		  )`, int64(olderThan.Seconds()))
	if err != nil {
		return 0, fmt.Errorf("find stale sms messages: %w", err)
	}
	var stale []staleSMS
	for rows.Next() {
		var x staleSMS
		if err := rows.Scan(&x.id, &x.projectID, &x.to, &x.senderID, &x.providerMessageID); err != nil {
			rows.Close()
			return 0, err
		}
		stale = append(stale, x)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	for _, x := range stale {
		data := map[string]any{
			"to": x.to, "status": "sent", "reason": "provider_cannot_confirm",
			"provider_message_id": x.providerMessageID,
		}
		if x.senderID != "" {
			data["sender_id"] = x.senderID
		}
		if _, err := insertEventTx(ctx, tx, x.projectID, "sms.delivery_unknown", "sms_message", x.id, data); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit mark sms delivery unknown: %w", err)
	}
	return len(stale), nil
}
