package store

import (
	"context"
	"fmt"
	"time"
)

// SMSConversationSummary summarizes two-way SMS history with one peer number.
type SMSConversationSummary struct {
	PeerNumber    string
	SenderID      *string
	LastDirection string // "outbound" | "inbound"
	LastBody      string
	LastStatus    *string
	LastAction    *string
	LastAt        time.Time
	MessageCount  int
	OutboundCount int
	InboundCount  int
	Suppressed    bool
}

// SMSConversationItem is one chronological entry in a peer SMS conversation.
type SMSConversationItem struct {
	ID                string
	Direction         string // "outbound" | "inbound"
	SenderID          *string
	FromNumber        *string
	ToNumber          *string
	Body              string
	MediaURLs         []string
	Status            *string
	Action            *string
	Keyword           *string
	ProviderMessageID *string
	LastError         *string
	CreatedAt         time.Time
	SentAt            *time.Time
	DeliveredAt       *time.Time
}

// SMSConversation holds chronological history and suppression state for one peer.
type SMSConversation struct {
	PeerNumber string
	Suppressed bool
	Messages   []SMSConversationItem
}

// ListSMSConversations groups outbound and inbound SMS rows by peer number,
// newest activity first, with optional sender_id and substring q filters.
func (s *Store) ListSMSConversations(ctx context.Context, projectID, senderID, q string, limit int) ([]SMSConversationSummary, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{projectID}
	outFilter := "m.project_id = $1"
	inFilter := "i.project_id = $1"
	if senderID != "" {
		args = append(args, senderID)
		p := fmt.Sprintf("$%d", len(args))
		outFilter += " AND m.sender_id = " + p
		inFilter += " AND i.sender_id = " + p
	}
	outerWhere := ""
	if q != "" {
		args = append(args, "%"+q+"%")
		p := fmt.Sprintf("$%d", len(args))
		outerWhere = "WHERE l.peer_number ILIKE " + p + " OR l.body ILIKE " + p
	}
	args = append(args, limit)
	query := `
		WITH all_msgs AS (
			SELECT m.to_number AS peer_number,
			       m.sender_id,
			       'outbound'::text AS direction,
			       m.body,
			       m.status::text AS status,
			       NULL::text AS action,
			       m.created_at AS at,
			       m.id
			FROM sms_messages m
			WHERE ` + outFilter + `
			UNION ALL
			SELECT i.from_number AS peer_number,
			       i.sender_id,
			       'inbound'::text AS direction,
			       i.body,
			       NULL::text AS status,
			       i.action::text AS action,
			       COALESCE(i.received_at, i.created_at) AS at,
			       i.id
			FROM sms_inbound_messages i
			WHERE ` + inFilter + `
		),
		counts AS (
			SELECT peer_number,
			       count(*)::int AS message_count,
			       count(*) FILTER (WHERE direction = 'outbound')::int AS outbound_count,
			       count(*) FILTER (WHERE direction = 'inbound')::int AS inbound_count
			FROM all_msgs
			GROUP BY peer_number
		),
		latest AS (
			SELECT DISTINCT ON (peer_number)
			       peer_number, sender_id, direction, body, status, action, at, id
			FROM all_msgs
			ORDER BY peer_number, at DESC, id DESC
		)
		SELECT l.peer_number, l.sender_id, l.direction, l.body, l.status, l.action, l.at,
		       c.message_count, c.outbound_count, c.inbound_count,
		       EXISTS (
		           SELECT 1 FROM suppressions sup
		           WHERE sup.project_id = $1 AND sup.type = 'sms'
		             AND sup.address IS NOT NULL AND lower(sup.address) = lower(l.peer_number)
		       ) AS suppressed
		FROM latest l
		JOIN counts c ON c.peer_number = l.peer_number
		` + outerWhere + `
		ORDER BY l.at DESC, l.id DESC
		LIMIT $` + fmt.Sprintf("%d", len(args))
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list sms conversations: %w", err)
	}
	defer rows.Close()
	out := []SMSConversationSummary{}
	for rows.Next() {
		var item SMSConversationSummary
		if err := rows.Scan(
			&item.PeerNumber, &item.SenderID, &item.LastDirection, &item.LastBody,
			&item.LastStatus, &item.LastAction, &item.LastAt,
			&item.MessageCount, &item.OutboundCount, &item.InboundCount, &item.Suppressed,
		); err != nil {
			return nil, fmt.Errorf("scan sms conversation summary: %w", err)
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// GetSMSConversation returns the most recent limit messages with peerNumber
// ordered chronologically oldest-to-newest, plus current SMS suppression state.
func (s *Store) GetSMSConversation(ctx context.Context, projectID, peerNumber string, limit int) (SMSConversation, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	var suppressed bool
	if err := s.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM suppressions
			WHERE project_id = $1 AND type = 'sms'
			  AND address IS NOT NULL AND lower(address) = lower($2)
		)`, projectID, peerNumber).Scan(&suppressed); err != nil {
		return SMSConversation{}, fmt.Errorf("check sms conversation suppression: %w", err)
	}
	rows, err := s.db.Query(ctx, `
		SELECT id, direction, sender_id, from_number, to_number, body, media_urls,
		       status, action, keyword, provider_message_id, last_error,
		       created_at, sent_at, delivered_at
		FROM (
			SELECT m.id,
			       'outbound'::text AS direction,
			       m.sender_id,
			       NULL::text AS from_number,
			       m.to_number,
			       m.body,
			       m.media_urls,
			       m.status::text AS status,
			       NULL::text AS action,
			       NULL::text AS keyword,
			       m.provider_message_id,
			       m.last_error,
			       m.created_at,
			       m.sent_at,
			       m.delivered_at
			FROM sms_messages m
			WHERE m.project_id = $1 AND lower(m.to_number) = lower($2)
			UNION ALL
			SELECT i.id,
			       'inbound'::text AS direction,
			       i.sender_id,
			       i.from_number,
			       i.to_number,
			       i.body,
			       i.media_urls,
			       NULL::text AS status,
			       i.action::text AS action,
			       i.keyword,
			       i.provider_message_id,
			       NULL::text AS last_error,
			       COALESCE(i.received_at, i.created_at) AS created_at,
			       NULL::timestamptz AS sent_at,
			       NULL::timestamptz AS delivered_at
			FROM sms_inbound_messages i
			WHERE i.project_id = $1 AND lower(i.from_number) = lower($2)
		) recent
		ORDER BY created_at DESC, id DESC
		LIMIT $3`, projectID, peerNumber, limit)
	if err != nil {
		return SMSConversation{}, fmt.Errorf("get sms conversation: %w", err)
	}
	defer rows.Close()
	items := []SMSConversationItem{}
	for rows.Next() {
		var it SMSConversationItem
		if err := rows.Scan(
			&it.ID, &it.Direction, &it.SenderID, &it.FromNumber, &it.ToNumber,
			&it.Body, &it.MediaURLs, &it.Status, &it.Action, &it.Keyword,
			&it.ProviderMessageID, &it.LastError, &it.CreatedAt, &it.SentAt, &it.DeliveredAt,
		); err != nil {
			return SMSConversation{}, fmt.Errorf("scan sms conversation item: %w", err)
		}
		if it.MediaURLs == nil {
			it.MediaURLs = []string{}
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return SMSConversation{}, err
	}
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
	return SMSConversation{
		PeerNumber: peerNumber,
		Suppressed: suppressed,
		Messages:   items,
	}, nil
}
