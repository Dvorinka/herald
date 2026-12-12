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

// Contact is one audience address in a project. Properties is the raw JSON
// object as stored; the API validates that it is an object.
type Contact struct {
	ID           string
	ProjectID    string
	EmailAddress string
	Properties   json.RawMessage
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

const contactColumns = `id, project_id, email_address, properties, created_at, updated_at`

func scanContact(row pgx.Row) (Contact, error) {
	var c Contact
	if err := row.Scan(&c.ID, &c.ProjectID, &c.EmailAddress, &c.Properties, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return Contact{}, err
	}
	if len(c.Properties) == 0 {
		c.Properties = json.RawMessage("{}")
	}
	return c, nil
}

func contactEventData(c Contact) map[string]any {
	return map[string]any{"email_address": c.EmailAddress}
}

// CreateContact inserts one contact and its contact.created event in one
// transaction. The address must already be normalized by the caller.
func (s *Store) CreateContact(ctx context.Context, projectID, email string, properties json.RawMessage, actor EventActor) (Contact, error) {
	if len(properties) == 0 {
		properties = json.RawMessage("{}")
	}
	c := Contact{ID: id.New("ct"), ProjectID: projectID, EmailAddress: email, Properties: properties}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Contact{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := tx.QueryRow(ctx, `
		INSERT INTO contacts (id, project_id, email_address, properties)
		VALUES ($1, $2, $3, $4) RETURNING created_at, updated_at`,
		c.ID, projectID, email, properties).Scan(&c.CreatedAt, &c.UpdatedAt); err != nil {
		if isUniqueViolation(err) {
			return Contact{}, ErrExists
		}
		return Contact{}, fmt.Errorf("create contact: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "contact.created", "contact", c.ID, contactEventData(c), actor); err != nil {
		return Contact{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Contact{}, fmt.Errorf("commit contact: %w", err)
	}
	return c, nil
}

func (s *Store) GetContact(ctx context.Context, projectID, contactID string) (Contact, error) {
	c, err := scanContact(s.db.QueryRow(ctx, `SELECT `+contactColumns+` FROM contacts WHERE project_id = $1 AND id = $2`, projectID, contactID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Contact{}, ErrNotFound
	}
	if err != nil {
		return Contact{}, fmt.Errorf("read contact: %w", err)
	}
	return c, nil
}

// ListContacts pages newest first by id (ids are time-sorted), following
// the emails list: cursor is the last id of the previous page.
func (s *Store) ListContacts(ctx context.Context, projectID, q, cursor string, limit int) ([]Contact, string, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	where := "project_id = $1"
	args := []any{projectID}
	if strings.TrimSpace(q) != "" {
		args = append(args, strings.ToLower(q))
		where += fmt.Sprintf(" AND strpos(lower(email_address), $%d) > 0", len(args))
	}
	if cursor != "" {
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM contacts WHERE project_id = $1 AND id = $2)`, projectID, cursor).Scan(&exists); err != nil {
			return nil, "", err
		}
		if !exists {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, cursor)
		where += fmt.Sprintf(" AND id < $%d", len(args))
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(ctx, `SELECT `+contactColumns+` FROM contacts WHERE `+where+`
		ORDER BY id DESC LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, "", fmt.Errorf("list contacts: %w", err)
	}
	defer rows.Close()
	var out []Contact
	for rows.Next() {
		c, err := scanContact(rows)
		if err != nil {
			return nil, "", fmt.Errorf("scan contact: %w", err)
		}
		out = append(out, c)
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

// ListAllContacts returns every contact matching q, oldest first, for CSV
// export. Audience sizes fit comfortably in memory here.
func (s *Store) ListAllContacts(ctx context.Context, projectID, q string) ([]Contact, error) {
	where := "project_id = $1"
	args := []any{projectID}
	if strings.TrimSpace(q) != "" {
		args = append(args, strings.ToLower(q))
		where += fmt.Sprintf(" AND strpos(lower(email_address), $%d) > 0", len(args))
	}
	rows, err := s.db.Query(ctx, `SELECT `+contactColumns+` FROM contacts WHERE `+where+` ORDER BY id ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("export contacts: %w", err)
	}
	defer rows.Close()
	var out []Contact
	for rows.Next() {
		c, err := scanContact(rows)
		if err != nil {
			return nil, fmt.Errorf("scan contact: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// UpdateContact merges properties shallowly (a nil JSON value removes the
// key; the caller passes the already-decoded patch) and may change the
// address. props is nil when the caller sent no properties patch.
func (s *Store) UpdateContact(ctx context.Context, projectID, contactID string, email *string, props map[string]json.RawMessage, actor EventActor) (Contact, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Contact{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	c, err := scanContact(tx.QueryRow(ctx, `SELECT `+contactColumns+` FROM contacts WHERE project_id = $1 AND id = $2 FOR UPDATE`, projectID, contactID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Contact{}, ErrNotFound
	}
	if err != nil {
		return Contact{}, fmt.Errorf("read contact: %w", err)
	}
	if email != nil {
		c.EmailAddress = *email
	}
	if props != nil {
		merged := map[string]json.RawMessage{}
		if err := json.Unmarshal(c.Properties, &merged); err != nil {
			return Contact{}, fmt.Errorf("read contact properties: %w", err)
		}
		for k, v := range props {
			if string(v) == "null" {
				delete(merged, k)
			} else {
				merged[k] = v
			}
		}
		raw, err := json.Marshal(merged)
		if err != nil {
			return Contact{}, fmt.Errorf("merge contact properties: %w", err)
		}
		c.Properties = raw
	}
	if err := tx.QueryRow(ctx, `
		UPDATE contacts SET email_address = $2, properties = $3, updated_at = now()
		WHERE id = $1 RETURNING updated_at`, contactID, c.EmailAddress, c.Properties).Scan(&c.UpdatedAt); err != nil {
		if isUniqueViolation(err) {
			return Contact{}, ErrExists
		}
		return Contact{}, fmt.Errorf("update contact: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "contact.updated", "contact", c.ID, contactEventData(c), actor); err != nil {
		return Contact{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Contact{}, fmt.Errorf("commit contact update: %w", err)
	}
	return c, nil
}

func (s *Store) DeleteContact(ctx context.Context, projectID, contactID string, actor EventActor) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	c, err := scanContact(tx.QueryRow(ctx, `SELECT `+contactColumns+` FROM contacts WHERE project_id = $1 AND id = $2`, projectID, contactID))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("read contact: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM contacts WHERE project_id = $1 AND id = $2`, projectID, contactID); err != nil {
		return fmt.Errorf("delete contact: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "contact.deleted", "contact", c.ID, contactEventData(c), actor); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type ContactInput struct {
	EmailAddress string
	Properties   json.RawMessage
}

// ImportContacts inserts every entry in one transaction, skipping addresses
// the project already has. Each created contact gets its contact.created
// event in the same transaction.
func (s *Store) ImportContacts(ctx context.Context, projectID string, entries []ContactInput, actor EventActor) (created, existing int, err error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("begin contact import: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, in := range entries {
		props := in.Properties
		if len(props) == 0 {
			props = json.RawMessage("{}")
		}
		var idOut string
		err := tx.QueryRow(ctx, `
			INSERT INTO contacts (id, project_id, email_address, properties)
			VALUES ($1, $2, $3, $4) ON CONFLICT (project_id, email_address) DO NOTHING RETURNING id`,
			id.New("ct"), projectID, in.EmailAddress, props).Scan(&idOut)
		if errors.Is(err, pgx.ErrNoRows) {
			existing++
			continue
		}
		if err != nil {
			return 0, 0, fmt.Errorf("import contact: %w", err)
		}
		created++
		c := Contact{ID: idOut, EmailAddress: in.EmailAddress}
		if _, err := insertEventActorTx(ctx, tx, projectID, "contact.created", "contact", c.ID, contactEventData(c), actor); err != nil {
			return 0, 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, 0, fmt.Errorf("commit contact import: %w", err)
	}
	return created, existing, nil
}
