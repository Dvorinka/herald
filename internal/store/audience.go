package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
)

// ErrTopicNotFound distinguishes a missing topic from a missing contact in
// subscription writes; both answer 404 with different messages.
var ErrTopicNotFound = errors.New("topic not found")

// ErrSubscriptionNotPending means a double opt-in confirmation arrived after
// the subscription already left the pending state (confirmed, unsubscribed or
// replaced), so replaying an old token cannot change consent again.
var ErrSubscriptionNotPending = errors.New("subscription is not pending")

// Topic is a named subscription topic (newsletter, product updates, ...).
// Consent is per contact per topic; see subscriptions.
type Topic struct {
	ID        string
	ProjectID string
	Name      string
	CreatedAt time.Time
}

// Subscription is one contact's explicit state for one topic. No row means
// unset — never treated as subscribed or unsubscribed.
type Subscription struct {
	ContactID string
	TopicID   string
	Status    string // subscribed | unsubscribed
	UpdatedAt time.Time
}

// PropertyCondition is one segment condition on a contact property: either
// an equality value or a key-existence check.
type PropertyCondition struct {
	Equals *json.RawMessage `json:"equals,omitempty"`
	Exists *bool            `json:"exists,omitempty"`
}

type TopicCondition struct {
	TopicID string `json:"topic_id"`
	Status  string `json:"status"`
}

// EventCondition requires at least one matching event for the contact:
// directly on the contact (app events) or on an email sent to the
// contact's address. Bot-flagged opens/clicks never count.
type EventCondition struct {
	Type       string `json:"type"`
	WithinDays *int   `json:"within_days,omitempty"`
}

// SegmentDefinition is the saved filter shape. All present conditions must
// hold for a contact to match.
type SegmentDefinition struct {
	EmailContains string                       `json:"email_contains,omitempty"`
	Properties    map[string]PropertyCondition `json:"properties,omitempty"`
	Topic         *TopicCondition              `json:"topic,omitempty"`
	Event         *EventCondition              `json:"event,omitempty"`
}

// Segment is a named saved SegmentDefinition. ContactCount is filled on
// reads by evaluating the definition; it is never stored.
type Segment struct {
	ID           string
	ProjectID    string
	Name         string
	Definition   SegmentDefinition
	ContactCount int
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

const topicColumns = `id, project_id, name, created_at`

func scanTopic(row pgx.Row) (Topic, error) {
	var t Topic
	err := row.Scan(&t.ID, &t.ProjectID, &t.Name, &t.CreatedAt)
	return t, err
}

func (s *Store) CreateTopic(ctx context.Context, projectID, name string) (Topic, error) {
	t := Topic{ID: id.New("top"), ProjectID: projectID, Name: name}
	if err := s.db.QueryRow(ctx, `
		INSERT INTO topics (id, project_id, name) VALUES ($1, $2, $3) RETURNING created_at`,
		t.ID, projectID, name).Scan(&t.CreatedAt); err != nil {
		if isUniqueViolation(err) {
			return Topic{}, ErrExists
		}
		return Topic{}, fmt.Errorf("create topic: %w", err)
	}
	return t, nil
}

func (s *Store) GetTopic(ctx context.Context, projectID, topicID string) (Topic, error) {
	t, err := scanTopic(s.db.QueryRow(ctx, `SELECT `+topicColumns+` FROM topics WHERE project_id = $1 AND id = $2`, projectID, topicID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Topic{}, ErrNotFound
	}
	if err != nil {
		return Topic{}, fmt.Errorf("read topic: %w", err)
	}
	return t, nil
}

// TopicUnsubscribedAddresses returns the subset of addresses (lowercase
// mailboxes) whose contact in this project holds an explicit unsubscribed
// row for the topic or opted out of all marketing. Addresses with no contact, or no subscription row,
// are not in the set: a topic-scoped send drops only explicit opt-outs.
func (s *Store) TopicUnsubscribedAddresses(ctx context.Context, projectID, topicID string, addresses []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(addresses) == 0 {
		return out, nil
	}
	rows, err := s.db.Query(ctx, `
		SELECT c.email_address FROM contacts c
		WHERE c.project_id = $1 AND c.email_address = ANY($3)
		  AND (`+contactOptedOutSQL+` OR EXISTS (
			SELECT 1 FROM subscriptions s WHERE s.contact_id = c.id AND s.topic_id = $2 AND s.status = 'unsubscribed'))`, projectID, topicID, addresses)
	if err != nil {
		return nil, fmt.Errorf("read topic unsubscribes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var addr string
		if err := rows.Scan(&addr); err != nil {
			return nil, fmt.Errorf("scan topic unsubscribe: %w", err)
		}
		out[addr] = true
	}
	return out, rows.Err()
}

func (s *Store) ListTopics(ctx context.Context, projectID string) ([]Topic, error) {
	rows, err := s.db.Query(ctx, `SELECT `+topicColumns+` FROM topics WHERE project_id = $1 ORDER BY name ASC, id ASC`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list topics: %w", err)
	}
	defer rows.Close()
	out := []Topic{}
	for rows.Next() {
		t, err := scanTopic(rows)
		if err != nil {
			return nil, fmt.Errorf("scan topic: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) UpdateTopic(ctx context.Context, projectID, topicID, name string) (Topic, error) {
	t, err := scanTopic(s.db.QueryRow(ctx, `
		UPDATE topics SET name = $3 WHERE project_id = $1 AND id = $2 RETURNING `+topicColumns, projectID, topicID, name))
	if errors.Is(err, pgx.ErrNoRows) {
		return Topic{}, ErrNotFound
	}
	if err != nil {
		if isUniqueViolation(err) {
			return Topic{}, ErrExists
		}
		return Topic{}, fmt.Errorf("update topic: %w", err)
	}
	return t, nil
}

func (s *Store) DeleteTopic(ctx context.Context, projectID, topicID string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM topics WHERE project_id = $1 AND id = $2`, projectID, topicID)
	if err != nil {
		return fmt.Errorf("delete topic: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

const subscriptionColumns = `contact_id, topic_id, status, updated_at`

func (s *Store) ListSubscriptions(ctx context.Context, projectID, contactID string) ([]Subscription, error) {
	var exists bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM contacts WHERE project_id = $1 AND id = $2)`, projectID, contactID).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	rows, err := s.db.Query(ctx, `
		SELECT s.contact_id, s.topic_id, s.status, s.updated_at
		FROM subscriptions s JOIN contacts c ON c.id = s.contact_id
		WHERE c.project_id = $1 AND s.contact_id = $2 ORDER BY s.topic_id`, projectID, contactID)
	if err != nil {
		return nil, fmt.Errorf("list subscriptions: %w", err)
	}
	defer rows.Close()
	out := []Subscription{}
	for rows.Next() {
		var sub Subscription
		if err := rows.Scan(&sub.ContactID, &sub.TopicID, &sub.Status, &sub.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan subscription: %w", err)
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

// SetSubscription records one contact's state for one topic. Setting the
// state already recorded is a no-op (no event); an actual change upserts
// the row and writes contact.subscribed/unsubscribed in one transaction.
// consent carries extra event detail, as in UpdateContact.
func (s *Store) SetSubscription(ctx context.Context, projectID, contactID, topicID, status string, actor EventActor, consent ...map[string]any) (Subscription, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Subscription{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var contactExists, topicExists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM contacts WHERE project_id = $1 AND id = $2)`, projectID, contactID).Scan(&contactExists); err != nil {
		return Subscription{}, err
	}
	if !contactExists {
		return Subscription{}, ErrNotFound
	}
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM topics WHERE project_id = $1 AND id = $2)`, projectID, topicID).Scan(&topicExists); err != nil {
		return Subscription{}, err
	}
	if !topicExists {
		return Subscription{}, ErrTopicNotFound
	}
	sub := Subscription{ContactID: contactID, TopicID: topicID, Status: status}
	var current string
	err = tx.QueryRow(ctx, `SELECT status FROM subscriptions WHERE contact_id = $1 AND topic_id = $2 FOR UPDATE`, contactID, topicID).Scan(&current)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Subscription{}, fmt.Errorf("read subscription: %w", err)
	}
	if err == nil && current == status {
		if err := tx.QueryRow(ctx, `SELECT updated_at FROM subscriptions WHERE contact_id = $1 AND topic_id = $2`, contactID, topicID).Scan(&sub.UpdatedAt); err != nil {
			return Subscription{}, err
		}
		return sub, nil
	}
	if err := tx.QueryRow(ctx, `
		INSERT INTO subscriptions (contact_id, topic_id, status)
		VALUES ($1, $2, $3)
		ON CONFLICT (contact_id, topic_id) DO UPDATE SET status = EXCLUDED.status, updated_at = now()
		RETURNING updated_at`, contactID, topicID, status).Scan(&sub.UpdatedAt); err != nil {
		return Subscription{}, fmt.Errorf("set subscription: %w", err)
	}
	// 'pending' (double opt-in awaiting confirmation) writes no event:
	// the catalog has no pending type, and the confirmation itself writes
	// contact.subscribed when it lands.
	typ := ""
	switch status {
	case "subscribed":
		typ = "contact.subscribed"
	case "unsubscribed":
		typ = "contact.unsubscribed"
	}
	if typ != "" {
		data := map[string]any{"topic_id": topicID, "status": status}
		for _, extra := range consent {
			for k, v := range extra {
				data[k] = v
			}
		}
		if _, err := insertEventActorTx(ctx, tx, projectID, typ, "contact", contactID, data, actor); err != nil {
			return Subscription{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Subscription{}, fmt.Errorf("commit subscription: %w", err)
	}
	return sub, nil
}

// ConfirmPendingSubscription atomically promotes a pending subscription to
// subscribed and writes the contact.subscribed consent event. A token is only
// valid while the row is still pending, so replaying it after confirmation or
// after an unsubscribe fails without changing state.
func (s *Store) ConfirmPendingSubscription(ctx context.Context, projectID, contactID, topicID string, actor EventActor, consent map[string]any) (Subscription, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Subscription{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var status string
	err = tx.QueryRow(ctx, `
		SELECT s.status
		FROM subscriptions s
		JOIN contacts c ON c.id = s.contact_id
		JOIN topics t ON t.id = s.topic_id
		WHERE s.contact_id = $1 AND s.topic_id = $2
		  AND c.project_id = $3 AND t.project_id = $3
		FOR UPDATE OF s`, contactID, topicID, projectID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return Subscription{}, ErrNotFound
	}
	if err != nil {
		return Subscription{}, fmt.Errorf("read pending subscription: %w", err)
	}
	if status != "pending" {
		return Subscription{}, ErrSubscriptionNotPending
	}
	sub := Subscription{ContactID: contactID, TopicID: topicID, Status: "subscribed"}
	if err := tx.QueryRow(ctx, `
		UPDATE subscriptions SET status = 'subscribed', updated_at = now()
		WHERE contact_id = $1 AND topic_id = $2
		RETURNING updated_at`, contactID, topicID).Scan(&sub.UpdatedAt); err != nil {
		return Subscription{}, fmt.Errorf("confirm subscription: %w", err)
	}
	data := map[string]any{"topic_id": topicID, "status": "subscribed"}
	for k, v := range consent {
		data[k] = v
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "contact.subscribed", "contact", contactID, data, actor); err != nil {
		return Subscription{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Subscription{}, fmt.Errorf("commit subscription confirmation: %w", err)
	}
	return sub, nil
}

// GetSubscription returns one contact's explicit state for one topic.
func (s *Store) GetSubscription(ctx context.Context, projectID, contactID, topicID string) (Subscription, error) {
	var sub Subscription
	err := s.db.QueryRow(ctx, `
		SELECT s.contact_id, s.topic_id, s.status, s.updated_at
		FROM subscriptions s
		JOIN contacts c ON c.id = s.contact_id
		JOIN topics t ON t.id = s.topic_id
		WHERE c.project_id = $1 AND t.project_id = $1 AND s.contact_id = $2 AND s.topic_id = $3`,
		projectID, contactID, topicID).Scan(&sub.ContactID, &sub.TopicID, &sub.Status, &sub.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Subscription{}, ErrNotFound
	}
	if err != nil {
		return Subscription{}, fmt.Errorf("read subscription: %w", err)
	}
	return sub, nil
}

// DeleteSubscription removes one contact's subscription row (unset consent).
func (s *Store) DeleteSubscription(ctx context.Context, projectID, contactID, topicID string) error {
	tag, err := s.db.Exec(ctx, `
		DELETE FROM subscriptions s
		USING contacts c, topics t
		WHERE s.contact_id = c.id AND s.topic_id = t.id
		  AND c.project_id = $1 AND t.project_id = $1
		  AND s.contact_id = $2 AND s.topic_id = $3`, projectID, contactID, topicID)
	if err != nil {
		return fmt.Errorf("delete subscription: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// TopicContact is one contact with its explicit subscription status for a topic.
type TopicContact struct {
	Contact Contact
	Status  string
}

// ListTopicContacts returns every contact holding an explicit subscription
// row for the topic, newest first by contact id.
func (s *Store) ListTopicContacts(ctx context.Context, projectID, topicID string) ([]TopicContact, error) {
	var exists bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM topics WHERE project_id = $1 AND id = $2)`, projectID, topicID).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	rows, err := s.db.Query(ctx, `
		SELECT c.id, c.project_id, c.email_address, c.properties, c.created_at, c.updated_at, s.status
		FROM subscriptions s JOIN contacts c ON c.id = s.contact_id
		WHERE c.project_id = $1 AND s.topic_id = $2
		ORDER BY c.id DESC`, projectID, topicID)
	if err != nil {
		return nil, fmt.Errorf("list topic contacts: %w", err)
	}
	defer rows.Close()
	out := []TopicContact{}
	for rows.Next() {
		var tc TopicContact
		if err := rows.Scan(&tc.Contact.ID, &tc.Contact.ProjectID, &tc.Contact.EmailAddress, &tc.Contact.Properties, &tc.Contact.CreatedAt, &tc.Contact.UpdatedAt, &tc.Status); err != nil {
			return nil, fmt.Errorf("scan topic contact: %w", err)
		}
		if len(tc.Contact.Properties) == 0 {
			tc.Contact.Properties = json.RawMessage("{}")
		}
		out = append(out, tc)
	}
	return out, rows.Err()
}

const segmentColumns = `id, project_id, name, definition, created_at, updated_at`

func scanSegment(row pgx.Row) (Segment, error) {
	var seg Segment
	var raw json.RawMessage
	if err := row.Scan(&seg.ID, &seg.ProjectID, &seg.Name, &raw, &seg.CreatedAt, &seg.UpdatedAt); err != nil {
		return Segment{}, err
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &seg.Definition) // stored definitions were validated on write
	}
	return seg, nil
}

func (s *Store) CreateSegment(ctx context.Context, projectID, name string, def SegmentDefinition) (Segment, error) {
	raw, err := json.Marshal(def)
	if err != nil {
		return Segment{}, fmt.Errorf("segment definition: %w", err)
	}
	seg := Segment{ID: id.New("sg"), ProjectID: projectID, Name: name, Definition: def}
	if err := s.db.QueryRow(ctx, `
		INSERT INTO segments (id, project_id, name, definition) VALUES ($1, $2, $3, $4)
		RETURNING created_at, updated_at`, seg.ID, projectID, name, raw).Scan(&seg.CreatedAt, &seg.UpdatedAt); err != nil {
		if isUniqueViolation(err) {
			return Segment{}, ErrExists
		}
		return Segment{}, fmt.Errorf("create segment: %w", err)
	}
	seg.ContactCount, err = s.CountSegmentContacts(ctx, projectID, def)
	if err != nil {
		return Segment{}, err
	}
	return seg, nil
}

func (s *Store) GetSegment(ctx context.Context, projectID, segmentID string) (Segment, error) {
	seg, err := scanSegment(s.db.QueryRow(ctx, `SELECT `+segmentColumns+` FROM segments WHERE project_id = $1 AND id = $2`, projectID, segmentID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Segment{}, ErrNotFound
	}
	if err != nil {
		return Segment{}, fmt.Errorf("read segment: %w", err)
	}
	seg.ContactCount, err = s.CountSegmentContacts(ctx, projectID, seg.Definition)
	if err != nil {
		return Segment{}, err
	}
	return seg, nil
}

func (s *Store) ListSegments(ctx context.Context, projectID string) ([]Segment, error) {
	rows, err := s.db.Query(ctx, `SELECT `+segmentColumns+` FROM segments WHERE project_id = $1 ORDER BY created_at DESC, id DESC`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list segments: %w", err)
	}
	defer rows.Close()
	out := []Segment{}
	for rows.Next() {
		seg, err := scanSegment(rows)
		if err != nil {
			return nil, fmt.Errorf("scan segment: %w", err)
		}
		out = append(out, seg)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].ContactCount, err = s.CountSegmentContacts(ctx, projectID, out[i].Definition)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// UpdateSegment applies the non-nil fields. Both nil is rejected by the API.
func (s *Store) UpdateSegment(ctx context.Context, projectID, segmentID string, name *string, def *SegmentDefinition) (Segment, error) {
	seg, err := scanSegment(s.db.QueryRow(ctx, `SELECT `+segmentColumns+` FROM segments WHERE project_id = $1 AND id = $2`, projectID, segmentID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Segment{}, ErrNotFound
	}
	if err != nil {
		return Segment{}, fmt.Errorf("read segment: %w", err)
	}
	if name != nil {
		seg.Name = *name
	}
	if def != nil {
		seg.Definition = *def
	}
	raw, err := json.Marshal(seg.Definition)
	if err != nil {
		return Segment{}, fmt.Errorf("segment definition: %w", err)
	}
	if err := s.db.QueryRow(ctx, `
		UPDATE segments SET name = $2, definition = $3, updated_at = now()
		WHERE project_id = $1 AND id = $4 RETURNING updated_at`, projectID, seg.Name, raw, segmentID).Scan(&seg.UpdatedAt); err != nil {
		if isUniqueViolation(err) {
			return Segment{}, ErrExists
		}
		return Segment{}, fmt.Errorf("update segment: %w", err)
	}
	seg.ContactCount, err = s.CountSegmentContacts(ctx, projectID, seg.Definition)
	if err != nil {
		return Segment{}, err
	}
	return seg, nil
}

func (s *Store) DeleteSegment(ctx context.Context, projectID, segmentID string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM segments WHERE project_id = $1 AND id = $2`, projectID, segmentID)
	if err != nil {
		return fmt.Errorf("delete segment: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// CountSegmentContacts evaluates one definition over the project's contacts.
func (s *Store) CountSegmentContacts(ctx context.Context, projectID string, def SegmentDefinition) (int, error) {
	where, args := segmentWhere(projectID, def)
	var n int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM contacts c WHERE `+where, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("count segment contacts: %w", err)
	}
	return n, nil
}

// ListSegmentContacts pages the contacts matching one definition, newest
// first by id, with the same cursor rule as ListContacts.
func (s *Store) ListSegmentContacts(ctx context.Context, projectID string, def SegmentDefinition, cursor string, limit int) ([]Contact, string, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	where, args := segmentWhere(projectID, def)
	if cursor != "" {
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM contacts WHERE project_id = $1 AND id = $2)`, projectID, cursor).Scan(&exists); err != nil {
			return nil, "", err
		}
		if !exists {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, cursor)
		where += fmt.Sprintf(" AND c.id < $%d", len(args))
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(ctx, `SELECT c.id, c.project_id, c.email_address, c.properties, c.created_at, c.updated_at
		FROM contacts c WHERE `+where+` ORDER BY c.id DESC LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, "", fmt.Errorf("list segment contacts: %w", err)
	}
	defer rows.Close()
	var out []Contact
	for rows.Next() {
		ct, err := scanContact(rows)
		if err != nil {
			return nil, "", fmt.Errorf("scan contact: %w", err)
		}
		out = append(out, ct)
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

// segmentWhere builds the contacts filter for one definition; placeholders
// are numbered in argument order.
func segmentWhere(projectID string, def SegmentDefinition) (string, []any) {
	where := "c.project_id = $1"
	args := []any{projectID}
	// § marks a parameter so the jsonb ? operator survives substitution.
	add := func(cond string, vs ...any) {
		for _, v := range vs {
			args = append(args, v)
			cond = strings.Replace(cond, "§", fmt.Sprintf("$%d", len(args)), 1)
		}
		where += cond
	}
	if def.EmailContains != "" {
		add(" AND strpos(lower(c.email_address), §) > 0", strings.ToLower(def.EmailContains))
	}
	keys := make([]string, 0, len(def.Properties))
	for k := range def.Properties {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	for _, k := range keys {
		cond := def.Properties[k]
		switch {
		case cond.Equals != nil:
			probe, _ := json.Marshal(map[string]json.RawMessage{k: *cond.Equals})
			add(" AND c.properties @> §::jsonb", string(probe))
		case cond.Exists != nil && *cond.Exists:
			add(" AND c.properties ? §", k)
		case cond.Exists != nil:
			add(" AND NOT (c.properties ? §)", k)
		}
	}
	if def.Topic != nil {
		add(" AND EXISTS (SELECT 1 FROM subscriptions s WHERE s.contact_id = c.id AND s.topic_id = § AND s.status = §)",
			def.Topic.TopicID, def.Topic.Status)
	}
	if def.Event != nil {
		cond := ` AND EXISTS (SELECT 1 FROM events ev WHERE ev.project_id = c.project_id AND ev.type = §`
		args = append(args, def.Event.Type)
		cond = strings.Replace(cond, "§", fmt.Sprintf("$%d", len(args)), 1)
		if def.Event.WithinDays != nil {
			args = append(args, *def.Event.WithinDays)
			cond += fmt.Sprintf(" AND ev.created_at > now() - make_interval(days => $%d)", len(args))
		}
		if def.Event.Type == "email.opened" || def.Event.Type == "email.clicked" {
			cond += " AND coalesce(ev.data->>'bot', 'false') <> 'true'"
		}
		cond += ` AND ((ev.subject_type = 'contact' AND ev.subject_id = c.id) OR (ev.subject_type = 'email' AND EXISTS (SELECT 1 FROM email_recipients r WHERE r.email_id = ev.subject_id AND r.address = c.email_address)))`
		where += cond + ")"
	}
	return where, args
}
