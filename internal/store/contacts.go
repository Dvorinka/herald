package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
)

type Contact struct {
	ID         string
	ProjectID  string
	Email      string
	Properties map[string]any
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

type ContactFilter struct {
	Email  string
	Q      string
	Cursor string
	Limit  int
}

type ContactImportRow struct {
	Email      string
	Properties map[string]any
	// Row is the caller's 1-based import row number, used only to report rows
	// whose merged properties would exceed the contact invariant.
	Row int
}

type ContactImportInvalidRow struct {
	Row     int
	Message string
}

const (
	MaxContactProperties    = 100
	MaxContactPropertyBytes = 64 << 10
	MaxContactPropertyDepth = 16
)

func ValidateContactPropertyKey(key string) error {
	if key == "" || utf8.RuneCountInString(key) > 80 {
		return errors.New("property names must be 1 to 80 characters")
	}
	if strings.TrimSpace(key) != key {
		return errors.New("property names must not start or end with whitespace")
	}
	if strings.EqualFold(key, "email") {
		return errors.New("email is a contact field, not a custom property")
	}
	for _, r := range key {
		if unicode.IsControl(r) {
			return errors.New("property names must not contain control characters")
		}
	}
	return nil
}

func contactJSONDepth(value any) int {
	switch v := value.(type) {
	case map[string]any:
		deepest := 0
		for _, child := range v {
			if depth := contactJSONDepth(child); depth > deepest {
				deepest = depth
			}
		}
		return deepest + 1
	case []any:
		deepest := 0
		for _, child := range v {
			if depth := contactJSONDepth(child); depth > deepest {
				deepest = depth
			}
		}
		return deepest + 1
	default:
		return 0
	}
}

// ValidateContactProperties enforces the free-JSONB invariant both for direct
// writes and for CSV rows merged into properties already stored.
func ValidateContactProperties(properties map[string]any) error {
	if len(properties) > MaxContactProperties {
		return fmt.Errorf("properties may have at most %d entries", MaxContactProperties)
	}
	for key, value := range properties {
		if err := ValidateContactPropertyKey(key); err != nil {
			return err
		}
		if contactJSONDepth(value) > MaxContactPropertyDepth {
			return fmt.Errorf("property values may nest at most %d levels", MaxContactPropertyDepth)
		}
	}
	raw, err := json.Marshal(properties)
	if err != nil || len(raw) > MaxContactPropertyBytes {
		return fmt.Errorf("properties may be at most %d bytes as JSON", MaxContactPropertyBytes)
	}
	return nil
}

func scanContact(row pgx.Row) (Contact, error) {
	var c Contact
	var raw []byte
	if err := row.Scan(&c.ID, &c.ProjectID, &c.Email, &raw, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return Contact{}, err
	}
	c.Properties = map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &c.Properties); err != nil {
			return Contact{}, fmt.Errorf("contact properties json: %w", err)
		}
	}
	return c, nil
}

func marshalContactProperties(properties map[string]any) (string, error) {
	if properties == nil {
		properties = map[string]any{}
	}
	raw, err := json.Marshal(properties)
	if err != nil {
		return "", fmt.Errorf("contact properties json: %w", err)
	}
	return string(raw), nil
}

const contactColumns = `id, project_id, email, properties, created_at, updated_at`

// CreateContact inserts the contact and its creation event atomically.
func (s *Store) CreateContact(ctx context.Context, projectID, email string, properties map[string]any) (Contact, error) {
	raw, err := marshalContactProperties(properties)
	if err != nil {
		return Contact{}, err
	}
	c := Contact{ID: id.New("con"), ProjectID: projectID, Email: email, Properties: properties}
	if c.Properties == nil {
		c.Properties = map[string]any{}
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Contact{}, err
	}
	defer tx.Rollback(ctx)
	if err := tx.QueryRow(ctx, `
		INSERT INTO contacts (id, project_id, email, properties) VALUES ($1, $2, $3, $4)
		RETURNING created_at, updated_at`, c.ID, projectID, email, raw).Scan(&c.CreatedAt, &c.UpdatedAt); err != nil {
		if isUniqueViolation(err) {
			return Contact{}, ErrExists
		}
		return Contact{}, fmt.Errorf("create contact: %w", err)
	}
	if _, err := insertEventTx(ctx, tx, projectID, "contact.created", "contact", c.ID, map[string]any{
		"detail": "Contact created", "email": email,
	}); err != nil {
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

func contactListWhere(projectID string, filter ContactFilter) (string, []any) {
	args := []any{projectID}
	where := "project_id = $1"
	if filter.Email != "" {
		args = append(args, filter.Email)
		where += fmt.Sprintf(" AND email = $%d", len(args))
	}
	if filter.Q != "" {
		args = append(args, "%"+filter.Q+"%")
		where += fmt.Sprintf(" AND (email ILIKE $%d OR properties::text ILIKE $%d)", len(args), len(args))
	}
	return where, args
}

// ListContacts pages newest first; the cursor is the last contact id returned.
func (s *Store) ListContacts(ctx context.Context, projectID string, filter ContactFilter) ([]Contact, string, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	where, args := contactListWhere(projectID, filter)
	if filter.Cursor != "" {
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM contacts WHERE project_id = $1 AND id = $2)`, projectID, filter.Cursor).Scan(&exists); err != nil {
			return nil, "", err
		}
		if !exists {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, filter.Cursor)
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
		contact, err := scanContact(rows)
		if err != nil {
			return nil, "", fmt.Errorf("scan contact: %w", err)
		}
		out = append(out, contact)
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

// ContactPropertyKeys returns the sorted union of custom-property keys that a
// CSV export must include. Cursor and limit in filter are deliberately ignored.
func (s *Store) ContactPropertyKeys(ctx context.Context, projectID string, filter ContactFilter) ([]string, error) {
	where, args := contactListWhere(projectID, filter)
	rows, err := s.db.Query(ctx, `
		SELECT DISTINCT prop.key
		FROM contacts CROSS JOIN LATERAL jsonb_object_keys(properties) AS prop (key)
		WHERE `+where+` ORDER BY prop.key`, args...)
	if err != nil {
		return nil, fmt.Errorf("contact property keys: %w", err)
	}
	defer rows.Close()
	keys := []string{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, fmt.Errorf("scan contact property key: %w", err)
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

// StreamContacts walks every contact matching the export filters in email
// order without materializing the project in memory. Cursor and limit are ignored.
func (s *Store) StreamContacts(ctx context.Context, projectID string, filter ContactFilter, yield func(Contact) error) error {
	where, args := contactListWhere(projectID, filter)
	rows, err := s.db.Query(ctx, `SELECT `+contactColumns+` FROM contacts WHERE `+where+` ORDER BY email, id`, args...)
	if err != nil {
		return fmt.Errorf("stream contacts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		contact, err := scanContact(rows)
		if err != nil {
			return fmt.Errorf("scan contact: %w", err)
		}
		if err := yield(contact); err != nil {
			return err
		}
	}
	return rows.Err()
}

// UpdateContact replaces the fields sent by the caller. No-op updates return
// the row unchanged without bumping updated_at or writing a duplicate event.
func (s *Store) UpdateContact(ctx context.Context, projectID, contactID string, email *string, properties *map[string]any) (Contact, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Contact{}, err
	}
	defer tx.Rollback(ctx)
	c, err := scanContact(tx.QueryRow(ctx, `SELECT `+contactColumns+` FROM contacts WHERE project_id = $1 AND id = $2 FOR UPDATE`, projectID, contactID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Contact{}, ErrNotFound
	}
	if err != nil {
		return Contact{}, fmt.Errorf("read contact: %w", err)
	}
	changed := []string{}
	if email != nil && *email != c.Email {
		c.Email = *email
		changed = append(changed, "email")
	}
	if properties != nil {
		next := *properties
		if next == nil {
			next = map[string]any{}
		}
		if !reflect.DeepEqual(c.Properties, next) {
			c.Properties = next
			changed = append(changed, "properties")
		}
	}
	if len(changed) == 0 {
		return c, nil
	}
	raw, err := marshalContactProperties(c.Properties)
	if err != nil {
		return Contact{}, err
	}
	if err := tx.QueryRow(ctx, `
		UPDATE contacts SET email = $2, properties = $3, updated_at = now() WHERE id = $1
		RETURNING updated_at`, c.ID, c.Email, raw).Scan(&c.UpdatedAt); err != nil {
		if isUniqueViolation(err) {
			return Contact{}, ErrExists
		}
		return Contact{}, fmt.Errorf("update contact: %w", err)
	}
	if _, err := insertEventTx(ctx, tx, projectID, "contact.updated", "contact", c.ID, map[string]any{
		"detail": "Contact updated", "email": c.Email, "changed_fields": changed,
	}); err != nil {
		return Contact{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Contact{}, fmt.Errorf("commit contact update: %w", err)
	}
	return c, nil
}

// DeleteContact removes the row and records the deletion in the same transaction.
func (s *Store) DeleteContact(ctx context.Context, projectID, contactID string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var email string
	if err := tx.QueryRow(ctx, `DELETE FROM contacts WHERE project_id = $1 AND id = $2 RETURNING email`, projectID, contactID).Scan(&email); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("delete contact: %w", err)
	}
	if _, err := insertEventTx(ctx, tx, projectID, "contact.deleted", "contact", contactID, map[string]any{
		"detail": "Contact deleted", "email": email,
	}); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit contact delete: %w", err)
	}
	return nil
}

// ImportContacts upserts validated rows by normalized email. Existing contacts
// merge only the imported keys; unchanged rows write no event and are not counted.
func (s *Store) ImportContacts(ctx context.Context, projectID string, rows []ContactImportRow) (created, updated int, invalid []ContactImportInvalidRow, err error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return 0, 0, nil, err
	}
	defer tx.Rollback(ctx)
	for i, row := range rows {
		if row.Properties == nil {
			row.Properties = map[string]any{}
		}
		rowNumber := row.Row
		if rowNumber == 0 {
			rowNumber = i + 1
		}
		var existingID string
		var existingRaw []byte
		err := tx.QueryRow(ctx, `SELECT id, properties FROM contacts WHERE project_id = $1 AND email = $2 FOR UPDATE`, projectID, row.Email).Scan(&existingID, &existingRaw)
		if errors.Is(err, pgx.ErrNoRows) {
			raw, merr := marshalContactProperties(row.Properties)
			if merr != nil {
				return 0, 0, nil, merr
			}
			contactID := id.New("con")
			if _, err := tx.Exec(ctx, `INSERT INTO contacts (id, project_id, email, properties) VALUES ($1, $2, $3, $4)`, contactID, projectID, row.Email, raw); err != nil {
				return 0, 0, nil, fmt.Errorf("import contact: %w", err)
			}
			if _, err := insertEventTx(ctx, tx, projectID, "contact.created", "contact", contactID, map[string]any{
				"detail": "Contact imported", "email": row.Email,
			}); err != nil {
				return 0, 0, nil, err
			}
			created++
			continue
		}
		if err != nil {
			return 0, 0, nil, fmt.Errorf("read imported contact: %w", err)
		}
		existing := map[string]any{}
		if len(existingRaw) > 0 {
			if err := json.Unmarshal(existingRaw, &existing); err != nil {
				return 0, 0, nil, fmt.Errorf("imported contact properties json: %w", err)
			}
		}
		merged := make(map[string]any, len(existing)+len(row.Properties))
		for key, value := range existing {
			merged[key] = value
		}
		changedKeys := []string{}
		for key, value := range row.Properties {
			old, ok := merged[key]
			if !ok || !reflect.DeepEqual(old, value) {
				merged[key] = value
				changedKeys = append(changedKeys, key)
			}
		}
		if len(changedKeys) == 0 {
			continue
		}
		if err := ValidateContactProperties(merged); err != nil {
			invalid = append(invalid, ContactImportInvalidRow{Row: rowNumber, Message: err.Error()})
			continue
		}
		sort.Strings(changedKeys)
		raw, err := marshalContactProperties(merged)
		if err != nil {
			return 0, 0, nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE contacts SET properties = $2, updated_at = now() WHERE id = $1`, existingID, raw); err != nil {
			return 0, 0, nil, fmt.Errorf("update imported contact: %w", err)
		}
		if _, err := insertEventTx(ctx, tx, projectID, "contact.updated", "contact", existingID, map[string]any{
			"detail": "Contact updated by CSV import", "email": row.Email, "changed_fields": []string{"properties"}, "changed_keys": changedKeys,
		}); err != nil {
			return 0, 0, nil, err
		}
		updated++
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, 0, nil, fmt.Errorf("commit contact import: %w", err)
	}
	return created, updated, invalid, nil
}
