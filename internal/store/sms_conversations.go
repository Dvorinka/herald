package store

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// DigitsOnly strips formatting punctuation so phone queries such as "777 000"
// match normalized E.164 values like "+420777000123".
func DigitsOnly(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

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
	UnreadCount   int
	Suppressed    bool
	ContactID     *string
	ContactName   *string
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

// ListSMSConversations returns the first page of SMS conversations (kept for
// existing callers); prefer ListSMSConversationsPaged for cursor pagination.
func (s *Store) ListSMSConversations(ctx context.Context, projectID, senderID, q string, limit int) ([]SMSConversationSummary, error) {
	items, _, err := s.ListSMSConversationsPaged(ctx, projectID, senderID, q, "", limit)
	return items, err
}

func parseConvCursor(cursor string) (time.Time, string, error) {
	tsStr, id, ok := strings.Cut(cursor, ":")
	if !ok || id == "" {
		return time.Time{}, "", ErrInvalidCursor
	}
	ns, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return time.Time{}, "", ErrInvalidCursor
	}
	return time.Unix(0, ns).UTC(), id, nil
}

// ListSMSConversationsPaged reads materialized `conversations` rows newest
// first, keyset-paginated by "<last_at_unix_nano>:<id>", with normalized phone
// digit matching and contact-name enrichment for the returned page.
func (s *Store) ListSMSConversationsPaged(ctx context.Context, projectID, senderID, q, cursor string, limit int) ([]SMSConversationSummary, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{projectID}
	where := "c.project_id = $1 AND c.channel = 'sms'"
	if senderID != "" {
		args = append(args, senderID)
		where += fmt.Sprintf(" AND c.sender_id = $%d", len(args))
	}
	if q != "" {
		args = append(args, likeContains(q))
		p := fmt.Sprintf("$%d", len(args))
		digits := DigitsOnly(q)
		if len(digits) >= 3 {
			args = append(args, "%"+digits+"%")
			pd := fmt.Sprintf("$%d", len(args))
			where += fmt.Sprintf(" AND (c.peer_address ILIKE %s OR c.last_body ILIKE %s OR c.peer_digits LIKE %s)", p, p, pd)
		} else {
			where += fmt.Sprintf(" AND (c.peer_address ILIKE %s OR c.last_body ILIKE %s)", p, p)
		}
	}
	if cursor != "" {
		curTime, curID, err := parseConvCursor(cursor)
		if err != nil {
			return nil, "", err
		}
		args = append(args, curTime, curID)
		where += fmt.Sprintf(" AND (c.last_at, c.id) < ($%d, $%d)", len(args)-1, len(args))
	}
	args = append(args, limit+1)
	query := `
		SELECT c.id, c.peer_address, c.peer_digits, c.sender_id, c.last_direction, c.last_body,
		       c.last_status, c.last_action, c.last_at,
		       c.message_count, c.outbound_count, c.inbound_count, c.unread_count,
		       EXISTS (
		           SELECT 1 FROM suppressions sup
		           WHERE sup.project_id = $1 AND sup.type = 'sms'
		             AND sup.address IS NOT NULL AND lower(sup.address) = lower(c.peer_address)
		       ) AS suppressed
		FROM conversations c
		WHERE ` + where + `
		ORDER BY c.last_at DESC, c.id DESC
		LIMIT $` + fmt.Sprintf("%d", len(args))
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, "", fmt.Errorf("list sms conversations: %w", err)
	}
	defer rows.Close()
	type convRow struct {
		id     string
		digits string
		item   SMSConversationSummary
	}
	raw := []convRow{}
	digitsSet := []string{}
	seenDigits := map[string]bool{}
	for rows.Next() {
		var r convRow
		if err := rows.Scan(
			&r.id, &r.item.PeerNumber, &r.digits, &r.item.SenderID, &r.item.LastDirection, &r.item.LastBody,
			&r.item.LastStatus, &r.item.LastAction, &r.item.LastAt,
			&r.item.MessageCount, &r.item.OutboundCount, &r.item.InboundCount, &r.item.UnreadCount,
			&r.item.Suppressed,
		); err != nil {
			return nil, "", fmt.Errorf("scan sms conversation summary: %w", err)
		}
		raw = append(raw, r)
		if r.digits != "" && !seenDigits[r.digits] {
			seenDigits[r.digits] = true
			digitsSet = append(digitsSet, r.digits)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(raw) > limit {
		last := raw[limit-1]
		next = fmt.Sprintf("%d:%s", last.item.LastAt.UTC().UnixNano(), last.id)
		raw = raw[:limit]
	}

	// Best-effort contact name lookup for phone matches on this page.
	type contactMatch struct {
		id   string
		name string
	}
	byDigits := map[string]contactMatch{}
	if len(digitsSet) > 0 {
		cRows, cerr := s.db.Query(ctx, `
			SELECT id,
			       coalesce(nullif(trim(coalesce(properties->>'first_name','') || ' ' || coalesce(properties->>'last_name','')), ''),
			                nullif(properties->>'name', ''),
			                email_address),
			       regexp_replace(coalesce(properties->>'phone', ''), '[^0-9]', '', 'g') AS pd
			FROM contacts
			WHERE project_id = $1
			  AND properties ? 'phone'
			  AND regexp_replace(coalesce(properties->>'phone', ''), '[^0-9]', '', 'g') = ANY($2::text[])`,
			projectID, digitsSet)
		if cerr == nil {
			defer cRows.Close()
			for cRows.Next() {
				var cid, cname, pd string
				if err := cRows.Scan(&cid, &cname, &pd); err == nil && pd != "" {
					if _, exists := byDigits[pd]; !exists {
						byDigits[pd] = contactMatch{id: cid, name: cname}
					}
				}
			}
		}
	}

	out := make([]SMSConversationSummary, 0, len(raw))
	for _, r := range raw {
		if m, ok := byDigits[r.digits]; ok {
			cid, cname := m.id, m.name
			r.item.ContactID = &cid
			r.item.ContactName = &cname
		}
		out = append(out, r.item)
	}
	return out, next, nil
}

// MarkSMSConversationRead clears unread_count for one SMS conversation thread.
func (s *Store) MarkSMSConversationRead(ctx context.Context, projectID, peerNumber string) (bool, error) {
	tag, err := s.db.Exec(ctx, `
		UPDATE conversations
		SET unread_count = 0, last_read_at = now(), updated_at = now()
		WHERE project_id = $1 AND channel = 'sms' AND lower(peer_address) = lower($2)`,
		projectID, peerNumber)
	if err != nil {
		return false, fmt.Errorf("mark sms conversation read: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// GetSMSConversation returns the most recent limit messages with peerNumber
// ordered chronologically oldest-to-newest, plus current SMS suppression state.
func (s *Store) GetSMSConversation(ctx context.Context, projectID, peerNumber string, limit int) (SMSConversation, error) {
	conv, _, err := s.GetSMSConversationPaged(ctx, projectID, peerNumber, "", limit)
	return conv, err
}

// GetSMSConversationPaged returns up to limit messages ordered oldest-to-newest
// ending strictly before beforeCursor ("<created_at_unix_nano>:<id>") when set.
func (s *Store) GetSMSConversationPaged(ctx context.Context, projectID, peerNumber, beforeCursor string, limit int) (SMSConversation, string, error) {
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
		return SMSConversation{}, "", fmt.Errorf("check sms conversation suppression: %w", err)
	}
	args := []any{projectID, peerNumber}
	beforeClause := ""
	if beforeCursor != "" {
		bt, bid, err := parseConvCursor(beforeCursor)
		if err != nil {
			return SMSConversation{}, "", err
		}
		args = append(args, bt, bid)
		beforeClause = fmt.Sprintf("WHERE (created_at, id) < ($%d, $%d)", len(args)-1, len(args))
	}
	args = append(args, limit+1)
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
		`+beforeClause+`
		ORDER BY created_at DESC, id DESC
		LIMIT $`+fmt.Sprintf("%d", len(args)), args...)
	if err != nil {
		return SMSConversation{}, "", fmt.Errorf("get sms conversation: %w", err)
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
			return SMSConversation{}, "", fmt.Errorf("scan sms conversation item: %w", err)
		}
		if it.MediaURLs == nil {
			it.MediaURLs = []string{}
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return SMSConversation{}, "", err
	}
	next := ""
	if len(items) > limit {
		oldest := items[limit-1]
		next = fmt.Sprintf("%d:%s", oldest.CreatedAt.UTC().UnixNano(), oldest.ID)
		items = items[:limit]
	}
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
	return SMSConversation{
		PeerNumber: peerNumber,
		Suppressed: suppressed,
		Messages:   items,
	}, next, nil
}
