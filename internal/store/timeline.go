package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// TimelineItem is one entry of a contact's merged timeline: either a
// contact-scoped event or an email sent to the contact.
type TimelineItem struct {
	Kind       string // event | email
	ID         string
	OccurredAt time.Time
	Type       string         // event only
	Data       map[string]any // event only
	Sender     string         // email only
	Subject    string         // email only
	Status     string         // email only
}

// ListContactTimeline merges the contact's own events (app events,
// subscription changes, lifecycle) with emails sent to their address,
// newest first. The cursor is the previous page's last
// (occurred_at, id) pair, encoded as "<unixnano>|<id>" so it survives
// query-string encoding untouched.
func (s *Store) ListContactTimeline(ctx context.Context, projectID, contactID, cursor string, limit int) ([]TimelineItem, string, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	contact, err := s.GetContact(ctx, projectID, contactID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	var cursorAt *time.Time
	var cursorID string
	if cursor != "" {
		tsText, id, ok := strings.Cut(cursor, "|")
		if !ok {
			return nil, "", ErrInvalidCursor
		}
		nanos, err := strconv.ParseInt(tsText, 10, 64)
		if err != nil {
			return nil, "", ErrInvalidCursor
		}
		ts := time.Unix(0, nanos).UTC()
		cursorAt, cursorID = &ts, id
	}
	args := []any{projectID, contactID, contact.EmailAddress, cursorAt, cursorID, limit + 1}
	rows, err := s.db.Query(ctx, `
		SELECT kind, id, occurred_at, type, data, sender, subject, status FROM (
			SELECT 'event' AS kind, ev.id, ev.created_at AS occurred_at, ev.type,
				ev.data, '' AS sender, '' AS subject, '' AS status
			FROM events ev
			WHERE ev.project_id = $1 AND ev.subject_type = 'contact' AND ev.subject_id = $2
			UNION ALL
			SELECT 'email', e.id, e.created_at, '', '{}'::jsonb, e.sender, e.subject, e.status
			FROM emails e
			WHERE e.project_id = $1 AND EXISTS (
				SELECT 1 FROM email_recipients r WHERE r.email_id = e.id AND r.address = $3)
		) t
		WHERE $4::timestamptz IS NULL OR (t.occurred_at, t.id) < ($4, $5)
		ORDER BY t.occurred_at DESC, t.id DESC
		LIMIT $6`, args...)
	if err != nil {
		return nil, "", fmt.Errorf("list contact timeline: %w", err)
	}
	defer rows.Close()
	var out []TimelineItem
	for rows.Next() {
		var item TimelineItem
		if err := rows.Scan(&item.Kind, &item.ID, &item.OccurredAt, &item.Type, &item.Data, &item.Sender, &item.Subject, &item.Status); err != nil {
			return nil, "", fmt.Errorf("scan timeline item: %w", err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		last := out[limit-1]
		next = strconv.FormatInt(last.OccurredAt.UnixNano(), 10) + "|" + last.ID
		out = out[:limit]
	}
	return out, next, nil
}
