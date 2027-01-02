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

// Trigger fires one template send when an ingested app event matches its
// name and property filter.
type Trigger struct {
	ID           string
	ProjectID    string
	Name         string
	EventName    string
	Filter       json.RawMessage
	TemplateID   string
	From         string
	TopicID      *string
	DelaySeconds int
	Enabled      bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

const triggerColumns = `id, project_id, name, event_name, filter, template_id, from_address, topic_id, delay_seconds, enabled, created_at, updated_at`

func scanTrigger(row pgx.Row) (Trigger, error) {
	var t Trigger
	err := row.Scan(&t.ID, &t.ProjectID, &t.Name, &t.EventName, &t.Filter, &t.TemplateID, &t.From,
		&t.TopicID, &t.DelaySeconds, &t.Enabled, &t.CreatedAt, &t.UpdatedAt)
	if len(t.Filter) == 0 {
		t.Filter = json.RawMessage("{}")
	}
	return t, err
}

func (s *Store) CreateTrigger(ctx context.Context, t Trigger) (Trigger, error) {
	t.ID = id.New("trg")
	if len(t.Filter) == 0 {
		t.Filter = json.RawMessage("{}")
	}
	if err := s.db.QueryRow(ctx, `
		INSERT INTO triggers (id, project_id, name, event_name, filter, template_id, from_address, topic_id, delay_seconds, enabled)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING created_at, updated_at`,
		t.ID, t.ProjectID, t.Name, t.EventName, t.Filter, t.TemplateID, t.From, t.TopicID, t.DelaySeconds, t.Enabled,
	).Scan(&t.CreatedAt, &t.UpdatedAt); err != nil {
		if isUniqueViolation(err) {
			return Trigger{}, ErrExists
		}
		return Trigger{}, fmt.Errorf("create trigger: %w", err)
	}
	return t, nil
}

func (s *Store) GetTrigger(ctx context.Context, projectID, triggerID string) (Trigger, error) {
	t, err := scanTrigger(s.db.QueryRow(ctx, `SELECT `+triggerColumns+` FROM triggers WHERE project_id = $1 AND id = $2`, projectID, triggerID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Trigger{}, ErrNotFound
	}
	if err != nil {
		return Trigger{}, fmt.Errorf("read trigger: %w", err)
	}
	return t, nil
}

func (s *Store) ListTriggers(ctx context.Context, projectID string) ([]Trigger, error) {
	rows, err := s.db.Query(ctx, `SELECT `+triggerColumns+` FROM triggers WHERE project_id = $1 ORDER BY created_at DESC, id DESC`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list triggers: %w", err)
	}
	defer rows.Close()
	out := []Trigger{}
	for rows.Next() {
		t, err := scanTrigger(rows)
		if err != nil {
			return nil, fmt.Errorf("scan trigger: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ListEnabledTriggersForEvent returns enabled firing candidates for one
// event name; property-filter matching happens in the caller.
func (s *Store) ListEnabledTriggersForEvent(ctx context.Context, projectID, eventName string) ([]Trigger, error) {
	rows, err := s.db.Query(ctx, `SELECT `+triggerColumns+` FROM triggers WHERE project_id = $1 AND event_name = $2 AND enabled ORDER BY created_at ASC, id ASC`, projectID, eventName)
	if err != nil {
		return nil, fmt.Errorf("list triggers for event: %w", err)
	}
	defer rows.Close()
	out := []Trigger{}
	for rows.Next() {
		t, err := scanTrigger(rows)
		if err != nil {
			return nil, fmt.Errorf("scan trigger: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

type TriggerPatch struct {
	Name         *string
	EventName    *string
	Filter       json.RawMessage // nil = unchanged
	TemplateID   *string
	From         *string
	TopicID      **string // nil = unchanged; non-nil to null points at nil clear
	DelaySeconds *int
	Enabled      *bool
}

func (s *Store) UpdateTrigger(ctx context.Context, projectID, triggerID string, patch TriggerPatch) (Trigger, error) {
	t, err := scanTrigger(s.db.QueryRow(ctx, `SELECT `+triggerColumns+` FROM triggers WHERE project_id = $1 AND id = $2`, projectID, triggerID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Trigger{}, ErrNotFound
	}
	if err != nil {
		return Trigger{}, fmt.Errorf("read trigger: %w", err)
	}
	if patch.Name != nil {
		t.Name = *patch.Name
	}
	if patch.EventName != nil {
		t.EventName = *patch.EventName
	}
	if patch.Filter != nil {
		t.Filter = patch.Filter
	}
	if patch.TemplateID != nil {
		t.TemplateID = *patch.TemplateID
	}
	if patch.From != nil {
		t.From = *patch.From
	}
	if patch.TopicID != nil {
		t.TopicID = *patch.TopicID
	}
	if patch.DelaySeconds != nil {
		t.DelaySeconds = *patch.DelaySeconds
	}
	if patch.Enabled != nil {
		t.Enabled = *patch.Enabled
	}
	if err := s.db.QueryRow(ctx, `
		UPDATE triggers SET name = $2, event_name = $3, filter = $4, template_id = $5,
			from_address = $6, topic_id = $7, delay_seconds = $8, enabled = $9, updated_at = now()
		WHERE project_id = $1 AND id = $10 RETURNING updated_at`,
		projectID, t.Name, t.EventName, t.Filter, t.TemplateID, t.From, t.TopicID, t.DelaySeconds, t.Enabled, triggerID,
	).Scan(&t.UpdatedAt); err != nil {
		if isUniqueViolation(err) {
			return Trigger{}, ErrExists
		}
		return Trigger{}, fmt.Errorf("update trigger: %w", err)
	}
	return t, nil
}

func (s *Store) DeleteTrigger(ctx context.Context, projectID, triggerID string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM triggers WHERE project_id = $1 AND id = $2`, projectID, triggerID)
	if err != nil {
		return fmt.Errorf("delete trigger: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// IngestAppEvent stores one application event on a contact's timeline and
// queues its webhook fan-out in the same transaction.
func (s *Store) IngestAppEvent(ctx context.Context, projectID, name, contactID string, properties map[string]any, actor EventActor) (Event, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Event{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if properties == nil {
		properties = map[string]any{}
	}
	e, err := insertEventActorTx(ctx, tx, projectID, name, "contact", contactID, map[string]any{"properties": properties}, actor)
	if err != nil {
		return Event{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Event{}, fmt.Errorf("commit app event: %w", err)
	}
	return e, nil
}

// FindOrCreateContactByEmail returns the contact for an address, creating
// it (with the given properties) on first sight and merging properties
// into an existing contact.
func (s *Store) FindOrCreateContactByEmail(ctx context.Context, projectID, email string, properties json.RawMessage, actor EventActor) (Contact, error) {
	rows, err := s.db.Query(ctx, `SELECT `+contactColumns+` FROM contacts WHERE project_id = $1 AND email_address = $2`, projectID, email)
	if err != nil {
		return Contact{}, fmt.Errorf("find contact: %w", err)
	}
	found := false
	var existing Contact
	for rows.Next() {
		c, err := scanContact(rows)
		if err != nil {
			rows.Close()
			return Contact{}, err
		}
		existing, found = c, true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Contact{}, err
	}
	if !found {
		props := properties
		if len(props) == 0 {
			props = json.RawMessage("{}")
		}
		return s.CreateContact(ctx, projectID, email, props, actor)
	}
	if len(properties) == 0 || string(properties) == "{}" {
		return existing, nil
	}
	var patch map[string]json.RawMessage
	if err := json.Unmarshal(properties, &patch); err != nil {
		return Contact{}, fmt.Errorf("contact properties: %w", err)
	}
	return s.UpdateContact(ctx, projectID, existing.ID, nil, patch, actor)
}

// ListTriggerFirings pages the emails a trigger has sent (tagged at queue
// time), newest first by id.
func (s *Store) ListTriggerFirings(ctx context.Context, projectID, triggerID, cursor string, limit int) ([]Email, string, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	probe, _ := json.Marshal(map[string]string{"trigger": triggerID})
	where := "project_id = $1 AND tags @> $2::jsonb"
	args := []any{projectID, string(probe)}
	if cursor != "" {
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM emails WHERE project_id = $1 AND id = $2)`, projectID, cursor).Scan(&exists); err != nil {
			return nil, "", err
		}
		if !exists {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, cursor)
		where += fmt.Sprintf(" AND id < $%d", len(args))
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(ctx, `SELECT `+emailColumns+` FROM emails WHERE `+where+` ORDER BY id DESC LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, "", fmt.Errorf("list trigger firings: %w", err)
	}
	defer rows.Close()
	var out []Email
	for rows.Next() {
		e, err := s.scanEmail(rows)
		if err != nil {
			return nil, "", fmt.Errorf("scan email: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	for i := range out {
		recs, err := s.emailRecipients(ctx, out[i].ID)
		if err != nil {
			return nil, "", err
		}
		out[i].Recipients = recs
	}
	next := ""
	if len(out) > limit {
		next = out[limit-1].ID
		out = out[:limit]
	}
	return out, next, nil
}
