package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// DeliveryInput is one provider-reported delivery event applied to an
// email: a delivery confirmation, a delay, a bounce (with its class) or a
// complaint. Recipient is the affected address when the provider names one.
type DeliveryInput struct {
	Kind      string // delivered | delayed | bounced | complained
	Class     string // bounce class: hard | soft | block | unknown (bounced only)
	Recipient string
	Detail    string
	Data      map[string]any
}

// deliveryFeedbackStates are the statuses provider feedback may act on.
// Anything earlier means herald has not finished the handoff yet; the event
// is still recorded for audit but never moves the status.
func deliveryFeedbackState(status string) bool {
	return status == "sent" || status == "delayed" || status == "delivered"
}

// deliveryEdge reports whether target may replace current. Delivered can
// still go bounced or complained — a late DSN or FBL report is normal — but
// the terminal states never move again.
func deliveryEdge(current, target string) bool {
	switch target {
	case "delivered":
		return current == "sent" || current == "delayed" || current == "delivered"
	case "delayed":
		return current == "sent" || current == "delayed"
	case "bounced", "complained":
		return current == "sent" || current == "delayed" || current == "delivered"
	}
	return false
}

// RecordDelivery stores a provider feedback event and, when the email is in
// a feedback-eligible state and the transition is forward, moves its status.
// The event is written either way — late and out-of-order reports are audit
// data, not errors. It returns whether the status actually changed.
func (s *Store) RecordDelivery(ctx context.Context, emailID string, in DeliveryInput) (bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var projectID, status, messageID string
	if err := tx.QueryRow(ctx, `SELECT project_id, status, message_id FROM emails WHERE id = $1 FOR UPDATE`, emailID).Scan(&projectID, &status, &messageID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrNotFound
		}
		return false, fmt.Errorf("read email for delivery event: %w", err)
	}
	// Serialize duplicate SNS notifications with the status transition and
	// webhook fan-out. A separate preflight check races concurrent retries.
	if snsID, _ := in.Data["sns_message_id"].(string); snsID != "" {
		var seen bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM events
			WHERE subject_type = 'email' AND subject_id = $1 AND type = $2
			AND data->>'sns_message_id' = $3 AND coalesce(data->>'recipient', '') = $4)`,
			emailID, "email."+in.Kind, snsID, in.Recipient).Scan(&seen)
		if err != nil || seen {
			return false, err
		}
	}
	data := map[string]any{}
	for k, v := range in.Data {
		data[k] = v
	}
	// Delivery events carry the RFC Message-ID so callers can correlate
	// provider feedback with the message they submitted.
	data["message_id"] = messageID
	if in.Class != "" {
		data["bounce_class"] = in.Class
	}
	if in.Recipient != "" {
		data["recipient"] = in.Recipient
	}
	if in.Detail != "" {
		data["detail"] = in.Detail
	}
	ev, err := insertEventTx(ctx, tx, projectID, "email."+in.Kind, "email", emailID, data)
	if err != nil {
		return false, err
	}
	applied := deliveryFeedbackState(status) && deliveryEdge(status, in.Kind)
	if applied {
		if _, err := tx.Exec(ctx, `UPDATE emails SET status = $2, last_event_at = $3, updated_at = now() WHERE id = $1`, emailID, in.Kind, ev.CreatedAt); err != nil {
			return false, fmt.Errorf("apply delivery status: %w", err)
		}
		// The recipient row follows the email unless it already reached a
		// terminal state of its own.
		if in.Recipient != "" && in.Kind != "delayed" {
			if _, err := tx.Exec(ctx, `
				UPDATE email_recipients SET status = $3
				WHERE email_id = $1 AND lower(address) = lower($2)
				  AND status NOT IN ('bounced', 'complained', 'suppressed')`, emailID, in.Recipient, in.Kind); err != nil {
				return false, fmt.Errorf("mark recipient: %w", err)
			}
		}
	} else if _, err := tx.Exec(ctx, `UPDATE emails SET last_event_at = $2 WHERE id = $1`, emailID, ev.CreatedAt); err != nil {
		return false, fmt.Errorf("touch email: %w", err)
	}
	return applied, tx.Commit(ctx)
}

// EmailByID reads an email without a project scope. Provider feedback is
// matched by the unguessable email id inside the RFC Message-ID, so the
// lookup cannot leak across projects — it only ever writes events back.
func (s *Store) EmailByID(ctx context.Context, emailID string) (Email, error) {
	e, err := s.scanEmail(s.db.QueryRow(ctx, `SELECT `+emailColumns+` FROM emails WHERE id = $1`, emailID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Email{}, ErrNotFound
	}
	if err != nil {
		return Email{}, fmt.Errorf("read email by id: %w", err)
	}
	e.Recipients, err = s.emailRecipients(ctx, e.ID)
	return e, err
}

// EmailByProviderMessageID finds the email a provider ids in its feedback,
// for channels that carry the provider's own message id.
func (s *Store) EmailByProviderMessageID(ctx context.Context, provider, messageID string) (Email, error) {
	e, err := s.scanEmail(s.db.QueryRow(ctx, `SELECT `+emailColumns+` FROM emails WHERE provider = $1 AND provider_message_id = $2`, provider, messageID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Email{}, ErrNotFound
	}
	if err != nil {
		return Email{}, fmt.Errorf("read email by provider id: %w", err)
	}
	e.Recipients, err = s.emailRecipients(ctx, e.ID)
	return e, err
}

// EmailByMessageIDForRecipient resolves only an unambiguous exact match.
// A caller-owned Message-ID is unique within a project, not across projects.
func (s *Store) EmailByMessageIDForRecipient(ctx context.Context, projectID, messageID, recipient string) (Email, error) {
	rows, err := s.db.Query(ctx, `SELECT `+emailListColumns+` FROM emails e
		WHERE e.message_id = $1 AND e.mode = 'live' AND ($3 = '' OR e.project_id = $3) AND ($2 = '' OR EXISTS (
			SELECT 1 FROM email_recipients r WHERE r.email_id = e.id AND lower(r.address) = lower($2)
		)) LIMIT 2`, messageID, strings.TrimSpace(recipient), projectID)
	if err != nil {
		return Email{}, fmt.Errorf("read email by message id: %w", err)
	}
	e, err := pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (Email, error) {
		return s.scanEmail(row)
	})
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, pgx.ErrTooManyRows) {
		return Email{}, ErrNotFound
	}
	if err != nil {
		return Email{}, fmt.Errorf("read email by message id: %w", err)
	}
	e.Recipients, err = s.emailRecipients(ctx, e.ID)
	return e, err
}

// DeliveryEventExists reports whether an event of this kind carrying this
// provider message id is already stored for the email. Provider webhooks
// retry, so feedback handlers use it to apply one provider event once.
func (s *Store) DeliveryEventExists(ctx context.Context, emailID, kind, providerMessageID string) (bool, error) {
	var exists bool
	err := s.db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM events
		WHERE subject_type = 'email' AND subject_id = $1 AND type = $2
		  AND data->>'provider_message_id' = $3)`,
		emailID, "email."+kind, providerMessageID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check delivery event: %w", err)
	}
	return exists, nil
}

// CountRecentBounces counts stored bounce events for one recipient and
// class inside the window — the soft-bounce suppression signal.
func (s *Store) CountRecentBounces(ctx context.Context, projectID, recipient, class string, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `
		SELECT count(*) FROM events
		WHERE project_id = $1 AND type = 'email.bounced' AND subject_type = 'email'
		  AND data->>'recipient' = $2 AND data->>'bounce_class' = $3
		  AND created_at >= $4`, projectID, recipient, class, since).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count recent bounces: %w", err)
	}
	return n, nil
}
