package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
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

// ContactUnsubscribedProp is the reserved contact property that holds the
// project-wide marketing opt-out. Resend-compatible clients already write it;
// it outranks every topic subscription.
const ContactUnsubscribedProp = "unsubscribed"

// contactOptedOutSQL tests that property on contacts c. Text forms count
// because CSV imports store every value as a string.
const contactOptedOutSQL = `lower(coalesce(c.properties->>'unsubscribed', '')) IN ('true', '1', 'yes')`

// Unsubscribed reports the project-wide marketing opt-out.
func (c Contact) Unsubscribed() bool {
	switch strings.ToLower(FlattenProperties(c.Properties)[ContactUnsubscribedProp]) {
	case "true", "1", "yes":
		return true
	}
	return false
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

// emailSHA256 is the non-reversible stand-in for a deleted/erased
// contact's address in events that must outlive the contact row.
func emailSHA256(email string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(email))))
	return hex.EncodeToString(sum[:])
}

// contactDeletedEventData is the payload of contact.deleted /
// contact.erased: the contact id and a hash of the address — never the
// plaintext address, which would outlive the deletion it announces.
func contactDeletedEventData(c Contact) map[string]any {
	return map[string]any{"contact_id": c.ID, "email_sha256": emailSHA256(c.EmailAddress)}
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

// GetContactByEmail resolves a contact by its normalized address (case-insensitive).
func (s *Store) GetContactByEmail(ctx context.Context, projectID, email string) (Contact, error) {
	c, err := scanContact(s.db.QueryRow(ctx, `SELECT `+contactColumns+` FROM contacts WHERE project_id = $1 AND lower(email_address) = lower($2)`, projectID, strings.TrimSpace(email)))
	if errors.Is(err, pgx.ErrNoRows) {
		return Contact{}, ErrNotFound
	}
	if err != nil {
		return Contact{}, fmt.Errorf("read contact by email: %w", err)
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
//
// Changing the opt-out property also writes contact.unsubscribed or
// contact.subscribed with scope "all"; consent carries extra event detail
// such as the method and the broadcast that prompted it.
func (s *Store) UpdateContact(ctx context.Context, projectID, contactID string, email *string, props map[string]json.RawMessage, actor EventActor, consent ...map[string]any) (Contact, error) {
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
	wasOut := c.Unsubscribed()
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
	if isOut := c.Unsubscribed(); isOut != wasOut {
		status := "subscribed"
		if isOut {
			status = "unsubscribed"
		}
		data := map[string]any{"scope": "all", "status": status}
		for _, extra := range consent {
			for k, v := range extra {
				data[k] = v
			}
		}
		if _, err := insertEventActorTx(ctx, tx, projectID, "contact."+status, "contact", c.ID, data, actor); err != nil {
			return Contact{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Contact{}, fmt.Errorf("commit contact update: %w", err)
	}
	return c, nil
}

// SetContactOptOut records or clears the project-wide marketing opt-out. It
// is a no-op when the contact is already in that state.
func (s *Store) SetContactOptOut(ctx context.Context, projectID, contactID string, out bool, actor EventActor, consent map[string]any) error {
	c, err := s.GetContact(ctx, projectID, contactID)
	if err != nil || c.Unsubscribed() == out {
		return err
	}
	_, err = s.UpdateContact(ctx, projectID, contactID, nil,
		map[string]json.RawMessage{ContactUnsubscribedProp: json.RawMessage(strconv.FormatBool(out))}, actor, consent)
	return err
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
	if _, err := insertEventActorTx(ctx, tx, projectID, "contact.deleted", "contact", c.ID, contactDeletedEventData(c), actor); err != nil {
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

// ContactExport is the GDPR data export for one contact: the record and
// its properties, topic subscriptions, contact-scoped events, and recent
// sent-email metadata addressed to the contact. Herald has no separate
// list-membership table (topics/subscriptions are the consent model), so
// ListMemberships is always the empty list, kept for shape stability.
type ContactExport struct {
	Contact         Contact
	Subscriptions   []ContactSubscriptionExport
	ListMemberships []string
	Events          []ContactEventExport
	Emails          []ContactEmailExport
}

type ContactSubscriptionExport struct {
	TopicID   string
	TopicName string
	Status    string
	UpdatedAt time.Time
}

type ContactEventExport struct {
	ID        string
	Type      string
	Data      map[string]any
	CreatedAt time.Time
}

type ContactEmailExport struct {
	EmailID   string
	Subject   string
	Status    string
	CreatedAt time.Time
	SentAt    *time.Time
	Recipient string
	Kind      string
}

// ExportContactData assembles the export strictly within one project;
// a contact from another project is ErrNotFound.
func (s *Store) ExportContactData(ctx context.Context, projectID, contactID string) (ContactExport, error) {
	ct, err := s.GetContact(ctx, projectID, contactID)
	if err != nil {
		return ContactExport{}, err
	}
	out := ContactExport{Contact: ct, Subscriptions: []ContactSubscriptionExport{}, ListMemberships: []string{}, Events: []ContactEventExport{}, Emails: []ContactEmailExport{}}

	rows, err := s.db.Query(ctx, `
		SELECT s.topic_id, t.name, s.status, s.updated_at
		FROM subscriptions s JOIN topics t ON t.id = s.topic_id
		WHERE s.contact_id = $1 AND t.project_id = $2 ORDER BY t.name`, contactID, projectID)
	if err != nil {
		return ContactExport{}, fmt.Errorf("export contact subscriptions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var sub ContactSubscriptionExport
		if err := rows.Scan(&sub.TopicID, &sub.TopicName, &sub.Status, &sub.UpdatedAt); err != nil {
			return ContactExport{}, fmt.Errorf("scan subscription export: %w", err)
		}
		out.Subscriptions = append(out.Subscriptions, sub)
	}
	if err := rows.Err(); err != nil {
		return ContactExport{}, err
	}
	rows.Close()

	rows, err = s.db.Query(ctx, `
		SELECT id, type, data, created_at FROM events
		WHERE project_id = $1 AND subject_type = 'contact' AND subject_id = $2
		ORDER BY created_at ASC, id ASC`, projectID, contactID)
	if err != nil {
		return ContactExport{}, fmt.Errorf("export contact events: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ev ContactEventExport
		if err := rows.Scan(&ev.ID, &ev.Type, &ev.Data, &ev.CreatedAt); err != nil {
			return ContactExport{}, fmt.Errorf("scan contact event export: %w", err)
		}
		out.Events = append(out.Events, ev)
	}
	if err := rows.Err(); err != nil {
		return ContactExport{}, err
	}
	rows.Close()

	rows, err = s.db.Query(ctx, `
		SELECT e.id, e.subject, e.status, e.created_at, e.sent_at, r.kind
		FROM emails e JOIN email_recipients r ON r.email_id = e.id
		WHERE e.project_id = $1 AND lower(r.address) = lower($2)
		ORDER BY e.created_at DESC, e.id DESC LIMIT 100`, projectID, ct.EmailAddress)
	if err != nil {
		return ContactExport{}, fmt.Errorf("export contact emails: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var em ContactEmailExport
		em.Recipient = ct.EmailAddress
		if err := rows.Scan(&em.EmailID, &em.Subject, &em.Status, &em.CreatedAt, &em.SentAt, &em.Kind); err != nil {
			return ContactExport{}, fmt.Errorf("scan contact email export: %w", err)
		}
		out.Emails = append(out.Emails, em)
	}
	if err := rows.Err(); err != nil {
		return ContactExport{}, err
	}
	return out, nil
}

// EraseResult summarizes one EraseContact call.
type EraseResult struct {
	Erased               bool   `json:"erased"`
	ContactID            string `json:"contact_id"`
	SuppressionPreserved bool   `json:"suppression_preserved"`
	EventsRedacted       int    `json:"events_redacted"`
}

// EraseContact is the GDPR erasure path: transactional and idempotent.
// It deletes the contact (subscriptions and memberships cascade),
// redacts the address out of contact-scoped events (replaced by its
// SHA-256), records contact.erased with the hash only, and — when
// preserveSuppression is set and the contact had previously
// unsubscribed, bounced or complained — leaves an exact-address
// suppression behind so the opt-out keeps being honored. A repeat call
// (or a contact id unknown to this project) returns Erased=false.
func (s *Store) EraseContact(ctx context.Context, projectID, contactID string, preserveSuppression bool, actors ...EventActor) (EraseResult, error) {
	actor := firstActor(actors)
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return EraseResult{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	c, err := scanContact(tx.QueryRow(ctx, `SELECT `+contactColumns+` FROM contacts WHERE project_id = $1 AND id = $2 FOR UPDATE`, projectID, contactID))
	if errors.Is(err, pgx.ErrNoRows) {
		return EraseResult{Erased: false, ContactID: contactID}, nil
	}
	if err != nil {
		return EraseResult{}, fmt.Errorf("read contact for erasure: %w", err)
	}
	sum := emailSHA256(c.EmailAddress)

	// Did this address opt out? Unsubscribed topic, existing suppression,
	// or a sent email that bounced/complained.
	var optedOut bool
	var supType string
	if err := tx.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM subscriptions WHERE contact_id = $1 AND status = 'unsubscribed')`, contactID).Scan(&optedOut); err != nil {
		return EraseResult{}, fmt.Errorf("read contact consent: %w", err)
	}
	optedOut = optedOut || c.Unsubscribed()
	var supExists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM suppressions WHERE project_id = $1 AND lower(address) = lower($2))`, projectID, c.EmailAddress).Scan(&supExists); err != nil {
		return EraseResult{}, fmt.Errorf("read contact suppression: %w", err)
	}
	if supExists {
		optedOut = true
	}
	var bounced, complained bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM emails e JOIN email_recipients r ON r.email_id = e.id
			WHERE e.project_id = $1 AND lower(r.address) = lower($2)
			  AND (r.status = 'bounced' OR EXISTS (
			    SELECT 1 FROM events ev WHERE ev.project_id = e.project_id
			      AND ev.type = 'email.bounced' AND ev.subject_type = 'email'
			      AND ev.subject_id = e.id
			      AND lower(ev.data->>'recipient') = lower($2)))),
		       EXISTS (SELECT 1 FROM emails e JOIN email_recipients r ON r.email_id = e.id
			WHERE e.project_id = $1 AND lower(r.address) = lower($2)
			  AND (r.status = 'complained' OR EXISTS (
			    SELECT 1 FROM events ev WHERE ev.project_id = e.project_id
			      AND ev.type = 'email.complained' AND ev.subject_type = 'email'
			      AND ev.subject_id = e.id
			      AND lower(ev.data->>'recipient') = lower($2))))`,
		projectID, c.EmailAddress).Scan(&bounced, &complained); err != nil {
		return EraseResult{}, fmt.Errorf("read contact email outcomes: %w", err)
	}
	optedOut = optedOut || bounced || complained
	switch {
	case complained:
		supType = "complaint"
	case bounced:
		supType = "bounce"
	default:
		supType = "manual"
	}

	preserved := false
	if preserveSuppression && optedOut {
		if !supExists {
			reason := "gdpr-erasure-preserved-opt-out"
			if _, err := tx.Exec(ctx, `
				INSERT INTO suppressions (id, project_id, type, address, reason)
				VALUES ($1, $2, $3, $4, $5)`, id.New("sup"), projectID, supType, c.EmailAddress, reason); err != nil {
				return EraseResult{}, fmt.Errorf("preserve suppression on erasure: %w", err)
			}
		}
		preserved = true
	}

	// Redact the address out of every contact-scoped event.
	rows, err := tx.Query(ctx, `
		SELECT id, data FROM events
		WHERE project_id = $1 AND subject_type = 'contact' AND subject_id = $2`, projectID, contactID)
	if err != nil {
		return EraseResult{}, fmt.Errorf("read contact events for redaction: %w", err)
	}
	type evRow struct {
		id   string
		data map[string]any
	}
	var evs []evRow
	for rows.Next() {
		var r evRow
		if err := rows.Scan(&r.id, &r.data); err != nil {
			rows.Close()
			return EraseResult{}, fmt.Errorf("scan contact event: %w", err)
		}
		evs = append(evs, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return EraseResult{}, err
	}
	rows.Close()
	redacted := 0
	for _, r := range evs {
		data := r.data
		if data == nil {
			data = map[string]any{}
		}
		changed := false
		if _, ok := data["email_address"]; ok {
			delete(data, "email_address")
			changed = true
		}
		if _, ok := data["email_sha256"]; !ok {
			data["email_sha256"] = sum
			changed = true
		}
		raw, err := json.Marshal(data)
		if err != nil {
			return EraseResult{}, fmt.Errorf("redact contact event: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE events SET data = $2 WHERE id = $1 AND project_id = $3`, r.id, raw, projectID); err != nil {
			return EraseResult{}, fmt.Errorf("redact contact event: %w", err)
		}
		if changed {
			redacted++
		}
	}

	// Redact the address out of every queued webhook delivery for those
	// events too: request_body is a fan-out copy of the event data, and
	// a pending/claimed contact.* delivery would otherwise dispatch the
	// plaintext address after erasure. The dispatcher also reloads the
	// body before posting (see WebhookDeliveryRequestBody), so a claimed
	// delivery cannot win the race with its stale copy.
	if len(evs) > 0 {
		evIDs := make([]string, 0, len(evs))
		for _, r := range evs {
			evIDs = append(evIDs, r.id)
		}
		drows, err := tx.Query(ctx, `
			SELECT id, request_body FROM webhook_deliveries
			WHERE project_id = $1 AND event_id = ANY($2) FOR UPDATE`, projectID, evIDs)
		if err != nil {
			return EraseResult{}, fmt.Errorf("read contact webhook deliveries for redaction: %w", err)
		}
		type delRow struct {
			id   string
			body string
		}
		var dels []delRow
		for drows.Next() {
			var d delRow
			if err := drows.Scan(&d.id, &d.body); err != nil {
				drows.Close()
				return EraseResult{}, fmt.Errorf("scan webhook delivery for redaction: %w", err)
			}
			dels = append(dels, d)
		}
		if err := drows.Err(); err != nil {
			drows.Close()
			return EraseResult{}, err
		}
		drows.Close()
		for _, d := range dels {
			var body map[string]any
			if err := json.Unmarshal([]byte(d.body), &body); err != nil {
				return EraseResult{}, fmt.Errorf("redact webhook delivery %s: %w", d.id, err)
			}
			changed := false
			if _, ok := body["email_address"]; ok {
				delete(body, "email_address")
				body["email_sha256"] = sum
				changed = true
			}
			if dataObj, ok := body["data"].(map[string]any); ok {
				if _, ok := dataObj["email_address"]; ok {
					delete(dataObj, "email_address")
					dataObj["email_sha256"] = sum
					changed = true
				}
				if fields, ok := dataObj["fields"].(map[string]any); ok {
					if _, ok := fields["email_address"]; ok {
						delete(fields, "email_address")
						fields["email_sha256"] = sum
						dataObj["email_sha256"] = sum
						changed = true
					}
				}
			}
			if !changed {
				continue
			}
			raw, err := json.Marshal(body)
			if err != nil {
				return EraseResult{}, fmt.Errorf("redact webhook delivery %s: %w", d.id, err)
			}
			if _, err := tx.Exec(ctx, `UPDATE webhook_deliveries SET request_body = $2, updated_at = now() WHERE id = $1`, d.id, string(raw)); err != nil {
				return EraseResult{}, fmt.Errorf("redact webhook delivery %s: %w", d.id, err)
			}
		}
	}

	if _, err := tx.Exec(ctx, `DELETE FROM contacts WHERE project_id = $1 AND id = $2`, projectID, contactID); err != nil {
		return EraseResult{}, fmt.Errorf("erase contact: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "contact.erased", "contact", c.ID, contactDeletedEventData(c), actor); err != nil {
		return EraseResult{}, err
	}
	if _, err := AppendAuditRecordTx(ctx, tx, AuditRecordInput{
		ProjectID:    &projectID,
		ActorType:    actorTypeOf(actor),
		ActorID:      actorIDOf(actor),
		ActorIP:      actor.IP,
		Action:       "contact.erased",
		ResourceType: "contact",
		ResourceID:   contactID,
		Details:      json.RawMessage(`{"contact_id":"` + contactID + `","email_sha256":"` + sum + `"}`),
	}); err != nil {
		return EraseResult{}, fmt.Errorf("audit contact erasure: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return EraseResult{}, fmt.Errorf("commit contact erasure: %w", err)
	}
	return EraseResult{Erased: true, ContactID: contactID, SuppressionPreserved: preserved, EventsRedacted: redacted}, nil
}

func actorTypeOf(a EventActor) string {
	if a.UserID != "" {
		return "user"
	}
	if a.APIKeyID != "" {
		return "api_key"
	}
	return ""
}

func actorIDOf(a EventActor) string {
	if a.UserID != "" {
		return a.UserID
	}
	return a.APIKeyID
}
