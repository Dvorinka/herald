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

type Recipient struct {
	Kind    string
	Address string
	Status  string
}

type Email struct {
	ID                string
	ProjectID         string
	Status            string
	Sender            string
	Subject           string
	HTML              *string
	Text              *string
	ReplyTo           *string
	Headers           map[string]string
	Tags              map[string]string
	Provider          *string
	ProviderMessageID *string
	Attempts          int
	NextAttemptAt     time.Time
	ScheduledAt       *time.Time
	LastError         *string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	SentAt            *time.Time
	LastEventAt       *time.Time
	Recipients        []Recipient
}

type CreateEmailInput struct {
	ProjectID      string
	Sender         string
	Subject        string
	HTML           *string
	Text           *string
	ReplyTo        *string
	Headers        map[string]string
	Tags           map[string]string
	To             []string
	CC             []string
	BCC            []string
	ScheduledAt    *time.Time
	IdempotencyKey string
	BodyHash       []byte
	Dropped        map[string]Suppression
}

func scanEmail(row pgx.Row) (Email, error) {
	var e Email
	var headersRaw, tagsRaw []byte
	err := row.Scan(
		&e.ID, &e.ProjectID, &e.Status, &e.Sender, &e.Subject, &e.HTML, &e.Text, &e.ReplyTo,
		&headersRaw, &tagsRaw, &e.Provider, &e.ProviderMessageID, &e.Attempts, &e.NextAttemptAt,
		&e.ScheduledAt, &e.LastError, &e.CreatedAt, &e.UpdatedAt, &e.SentAt, &e.LastEventAt,
	)
	if err != nil {
		return Email{}, err
	}
	e.Headers = map[string]string{}
	e.Tags = map[string]string{}
	if len(headersRaw) > 0 {
		if err := json.Unmarshal(headersRaw, &e.Headers); err != nil {
			return Email{}, fmt.Errorf("email headers json: %w", err)
		}
	}
	if len(tagsRaw) > 0 {
		if err := json.Unmarshal(tagsRaw, &e.Tags); err != nil {
			return Email{}, fmt.Errorf("email tags json: %w", err)
		}
	}
	return e, nil
}

const emailColumns = `id, project_id, status, sender, subject, html, text, reply_to, headers, tags,
	provider, provider_message_id, attempts, next_attempt_at, scheduled_at, last_error,
	created_at, updated_at, sent_at, last_event_at`

func (s *Store) emailRecipients(ctx context.Context, emailID string) ([]Recipient, error) {
	rows, err := s.db.Query(ctx, `
		SELECT kind, address, status FROM email_recipients
		WHERE email_id = $1
		ORDER BY CASE kind WHEN 'to' THEN 0 WHEN 'cc' THEN 1 ELSE 2 END, address`, emailID)
	if err != nil {
		return nil, fmt.Errorf("email recipients: %w", err)
	}
	defer rows.Close()
	var out []Recipient
	for rows.Next() {
		var r Recipient
		if err := rows.Scan(&r.Kind, &r.Address, &r.Status); err != nil {
			return nil, fmt.Errorf("scan recipient: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func insertRecipientsTx(ctx context.Context, tx pgx.Tx, emailID string, kind string, addresses []string) error {
	for _, address := range addresses {
		if _, err := tx.Exec(ctx, `
			INSERT INTO email_recipients (email_id, kind, address) VALUES ($1, $2, $3)`, emailID, kind, address); err != nil {
			return fmt.Errorf("insert recipient: %w", err)
		}
	}
	return nil
}

func (s *Store) emailByIDTx(ctx context.Context, tx pgx.Tx, projectID, emailID string) (Email, error) {
	e, err := scanEmail(tx.QueryRow(ctx, `SELECT `+emailColumns+` FROM emails WHERE project_id = $1 AND id = $2`, projectID, emailID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Email{}, ErrNotFound
	}
	if err != nil {
		return Email{}, fmt.Errorf("read email: %w", err)
	}
	return e, nil
}

func (s *Store) idempotentEmailTx(ctx context.Context, tx pgx.Tx, projectID, key string, bodyHash []byte) (Email, bool, error) {
	if _, err := tx.Exec(ctx, `DELETE FROM idempotency_keys WHERE project_id = $1 AND expires_at <= now()`, projectID); err != nil {
		return Email{}, false, fmt.Errorf("sweep idempotency keys: %w", err)
	}
	var priorID string
	var priorHash []byte
	err := tx.QueryRow(ctx, `
		SELECT email_id, body_hash FROM idempotency_keys
		WHERE project_id = $1 AND key = $2`, projectID, key,
	).Scan(&priorID, &priorHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return Email{}, false, nil
	}
	if err != nil {
		return Email{}, false, fmt.Errorf("read idempotency key: %w", err)
	}
	if string(priorHash) != string(bodyHash) {
		return Email{}, false, ErrIdempotencyConflict
	}
	e, err := s.emailByIDTx(ctx, tx, projectID, priorID)
	return e, true, err
}

// FindIdempotentEmail returns an existing email before send-time suppression
// checks. CreateEmail repeats the check transactionally to cover racing sends.
func (s *Store) FindIdempotentEmail(ctx context.Context, projectID, key string, bodyHash []byte) (Email, bool, error) {
	if key == "" {
		return Email{}, false, nil
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Email{}, false, err
	}
	defer tx.Rollback(ctx)

	e, found, err := s.idempotentEmailTx(ctx, tx, projectID, key, bodyHash)
	if err != nil {
		return Email{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Email{}, false, err
	}
	if !found {
		return Email{}, false, nil
	}
	e.Recipients, err = s.emailRecipients(ctx, e.ID)
	return e, true, err
}

// CreateEmail inserts the outbound row, its recipients, its idempotency key
// and its first events in one transaction. The row exists before any provider
// attempt, as the outbox requires.
func (s *Store) CreateEmail(ctx context.Context, in CreateEmailInput) (Email, bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Email{}, false, err
	}
	defer tx.Rollback(ctx)

	if in.IdempotencyKey != "" {
		existing, found, err := s.idempotentEmailTx(ctx, tx, in.ProjectID, in.IdempotencyKey, in.BodyHash)
		if err != nil {
			return Email{}, false, err
		}
		if found {
			if err := tx.Commit(ctx); err != nil {
				return Email{}, false, err
			}
			existing.Recipients, err = s.emailRecipients(ctx, existing.ID)
			return existing, true, err
		}
	}

	status := "queued"
	if in.ScheduledAt != nil && in.ScheduledAt.After(time.Now()) {
		status = "scheduled"
	}
	if len(in.To)+len(in.CC)+len(in.BCC) == 0 {
		status = "suppressed"
	}
	e := Email{
		ID: id.New("em"), ProjectID: in.ProjectID, Status: status, Sender: in.Sender, Subject: in.Subject,
		HTML: in.HTML, Text: in.Text, ReplyTo: in.ReplyTo, Headers: in.Headers, Tags: in.Tags,
		ScheduledAt: in.ScheduledAt,
	}
	if e.Headers == nil {
		e.Headers = map[string]string{}
	}
	if e.Tags == nil {
		e.Tags = map[string]string{}
	}
	headersRaw, _ := json.Marshal(e.Headers)
	tagsRaw, _ := json.Marshal(e.Tags)
	err = tx.QueryRow(ctx, `
		INSERT INTO emails (id, project_id, status, sender, subject, html, text, reply_to, headers, tags, scheduled_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING created_at, updated_at, next_attempt_at`,
		e.ID, e.ProjectID, e.Status, e.Sender, e.Subject, e.HTML, e.Text, e.ReplyTo, string(headersRaw), string(tagsRaw), e.ScheduledAt,
	).Scan(&e.CreatedAt, &e.UpdatedAt, &e.NextAttemptAt)
	if err != nil {
		return Email{}, false, fmt.Errorf("insert email: %w", err)
	}
	for kind, addresses := range map[string][]string{"to": in.To, "cc": in.CC, "bcc": in.BCC} {
		if err := insertRecipientsTx(ctx, tx, e.ID, kind, addresses); err != nil {
			return Email{}, false, err
		}
		for _, address := range addresses {
			e.Recipients = append(e.Recipients, Recipient{Kind: kind, Address: address, Status: "queued"})
		}
	}

	eventType := "email.queued"
	detail := "Accepted by the API"
	if status == "scheduled" {
		eventType = "email.scheduled"
		detail = "Scheduled by the API"
	}
	if status == "suppressed" {
		eventType = "email.suppressed"
		detail = "Every recipient is on the suppression list; the provider was never called"
	}
	first, err := insertEventTx(ctx, tx, in.ProjectID, eventType, "email", e.ID, map[string]any{"detail": detail})
	if err != nil {
		return Email{}, false, err
	}
	last := first.CreatedAt
	for address, sup := range in.Dropped {
		ev, err := insertEventTx(ctx, tx, in.ProjectID, "email.suppressed", "email", e.ID, map[string]any{
			"detail":    address + " is on the suppression list and was dropped before provider handoff",
			"recipient": address,
			"reason":    sup.Reason,
		})
		if err != nil {
			return Email{}, false, err
		}
		last = ev.CreatedAt
	}
	if _, err := tx.Exec(ctx, `UPDATE emails SET last_event_at = $2 WHERE id = $1`, e.ID, last); err != nil {
		return Email{}, false, err
	}
	e.LastEventAt = &last

	if in.IdempotencyKey != "" {
		if _, err := tx.Exec(ctx, `
			INSERT INTO idempotency_keys (project_id, key, body_hash, email_id, expires_at)
			VALUES ($1, $2, $3, $4, now() + interval '24 hours')`, in.ProjectID, in.IdempotencyKey, in.BodyHash, e.ID); err != nil {
			if !isUniqueViolation(err) {
				return Email{}, false, fmt.Errorf("store idempotency key: %w", err)
			}
			// Two identical requests can race past the first SELECT. The unique
			// key is the arbiter: roll this email back and answer with the winner.
			_ = tx.Rollback(ctx)
			var priorID string
			var priorHash []byte
			qerr := s.db.QueryRow(ctx, `
				SELECT email_id, body_hash FROM idempotency_keys
				WHERE project_id = $1 AND key = $2`, in.ProjectID, in.IdempotencyKey,
			).Scan(&priorID, &priorHash)
			if qerr != nil {
				return Email{}, false, fmt.Errorf("read racing idempotency key: %w", qerr)
			}
			if string(priorHash) != string(in.BodyHash) {
				return Email{}, false, ErrIdempotencyConflict
			}
			existing, err := s.GetEmail(ctx, in.ProjectID, priorID)
			return existing, true, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Email{}, false, fmt.Errorf("commit email: %w", err)
	}
	return e, false, nil
}

func (s *Store) GetEmail(ctx context.Context, projectID, emailID string) (Email, error) {
	e, err := scanEmail(s.db.QueryRow(ctx, `SELECT `+emailColumns+` FROM emails WHERE project_id = $1 AND id = $2`, projectID, emailID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Email{}, ErrNotFound
	}
	if err != nil {
		return Email{}, fmt.Errorf("read email: %w", err)
	}
	e.Recipients, err = s.emailRecipients(ctx, emailID)
	if err != nil {
		return Email{}, err
	}
	return e, nil
}

// EmailFilter carries the exact email-list filters plus the free-text q.
type EmailFilter struct {
	Status   string
	Q        string
	TagKey   string
	TagValue string
	To       string
	From     string
	Domain   string
	Provider string
	Subject  string
	ID       string
	After    *time.Time
	Before   *time.Time
	Cursor   string
	Limit    int
}

// senderMailbox extracts the mailbox from a stored From value, which keeps
// the sender exactly as sent ("Acme Billing <billing@mail.acme.test>" or a
// bare address). The angle form is anchored at the end so a display name
// containing "<...>" text cannot win over the real address.
const senderMailbox = `coalesce(nullif(substring(sender from '<([^<>]+)>[[:space:]]*$'), ''), sender)`

// StatusCountCap caps the per-status facet counts: a count at the cap means
// "10,000 or more", so clients never need an exact full-table count.
const StatusCountCap = 10001

// InFlightStatus is the facet filter value grouping the not-yet-handed-off
// statuses; it is never stored on a row.
const InFlightStatus = "in_flight"

// emailListWhere builds the shared list filter clause. Cursor and limit are
// list-only concerns handled by ListEmails; includeStatus=false serves the
// facet counts, which respect every filter except status itself.
func emailListWhere(projectID string, filter EmailFilter, includeStatus bool) (string, []any) {
	args := []any{projectID}
	where := "project_id = $1"
	if includeStatus && filter.Status == InFlightStatus {
		where += " AND status IN ('scheduled', 'queued', 'sending')"
	} else if includeStatus && filter.Status != "" {
		args = append(args, filter.Status)
		where += fmt.Sprintf(" AND status = $%d", len(args))
	}
	if filter.TagKey != "" {
		args = append(args, filter.TagKey, filter.TagValue)
		where += fmt.Sprintf(" AND tags ->> $%d::text = $%d::text", len(args)-1, len(args))
	}
	if filter.To != "" {
		args = append(args, filter.To)
		where += fmt.Sprintf(` AND EXISTS (
			SELECT 1 FROM email_recipients r WHERE r.email_id = emails.id AND r.kind = 'to' AND lower(r.address) = lower($%d::text)
		)`, len(args))
	}
	if filter.From != "" {
		args = append(args, filter.From)
		where += fmt.Sprintf(" AND lower(%s) = lower($%d::text)", senderMailbox, len(args))
	}
	if filter.Domain != "" {
		args = append(args, filter.Domain)
		where += fmt.Sprintf(" AND lower(substring(%s from '@([^@]+)$')) = lower($%d::text)", senderMailbox, len(args))
	}
	if filter.Provider != "" {
		args = append(args, filter.Provider)
		where += fmt.Sprintf(" AND lower(provider) = lower($%d::text)", len(args))
	}
	if filter.Subject != "" {
		args = append(args, "%"+filter.Subject+"%")
		where += fmt.Sprintf(" AND subject ILIKE $%d", len(args))
	}
	if filter.ID != "" {
		args = append(args, filter.ID)
		where += fmt.Sprintf(" AND id = $%d", len(args))
	}
	if filter.After != nil {
		args = append(args, *filter.After)
		where += fmt.Sprintf(" AND created_at >= $%d", len(args))
	}
	if filter.Before != nil {
		args = append(args, *filter.Before)
		where += fmt.Sprintf(" AND created_at < $%d", len(args))
	}
	if filter.Q != "" {
		args = append(args, "%"+filter.Q+"%")
		n := len(args)
		where += fmt.Sprintf(` AND (sender ILIKE $%d OR subject ILIKE $%d OR EXISTS (
			SELECT 1 FROM jsonb_each_text(emails.tags) kv WHERE kv.value ILIKE $%d
		) OR EXISTS (
			SELECT 1 FROM email_recipients r WHERE r.email_id = emails.id AND r.address ILIKE $%d
		))`, n, n, n, n)
	}
	return where, args
}

// CountEmailsByStatus counts emails per status under the same filters as
// ListEmails except status, cursor and limit. Counts cap at StatusCountCap.
func (s *Store) CountEmailsByStatus(ctx context.Context, projectID string, filter EmailFilter) (map[string]int, error) {
	where, args := emailListWhere(projectID, filter, false)
	rows, err := s.db.Query(ctx, fmt.Sprintf(
		`SELECT status, LEAST(COUNT(*), %d) FROM emails WHERE %s GROUP BY status`, StatusCountCap, where), args...)
	if err != nil {
		return nil, fmt.Errorf("count emails by status: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return nil, fmt.Errorf("scan email status count: %w", err)
		}
		out[status] = count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// The derived in_flight facet sums its member statuses under the same cap
	// and is omitted when nothing is in flight, like an absent status.
	inFlight := out["scheduled"] + out["queued"] + out["sending"]
	if inFlight > StatusCountCap {
		inFlight = StatusCountCap
	}
	if inFlight > 0 {
		out[InFlightStatus] = inFlight
	}
	return out, nil
}

// ListEmails pages newest first. Q is intentionally simple v0.1 search over
// sender, subject, recipient and tag values; it is not a search engine.
func (s *Store) ListEmails(ctx context.Context, projectID string, filter EmailFilter) ([]Email, string, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	where, args := emailListWhere(projectID, filter, true)
	if filter.Cursor != "" {
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM emails WHERE project_id = $1 AND id = $2)`, projectID, filter.Cursor).Scan(&exists); err != nil {
			return nil, "", err
		}
		if !exists {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, filter.Cursor)
		where += fmt.Sprintf(" AND id < $%d", len(args))
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(ctx, `SELECT `+emailColumns+` FROM emails WHERE `+where+`
		ORDER BY id DESC LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, "", fmt.Errorf("list emails: %w", err)
	}
	defer rows.Close()
	var out []Email
	for rows.Next() {
		e, err := scanEmail(rows)
		if err != nil {
			return nil, "", fmt.Errorf("scan email: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		next = out[limit-1].ID
		out = out[:limit]
	}
	for i := range out {
		out[i].Recipients, err = s.emailRecipients(ctx, out[i].ID)
		if err != nil {
			return nil, "", err
		}
	}
	return out, next, nil
}

// ClaimEmail atomically moves one due outbound row to sending. A crashed
// sending row becomes claimable again after two minutes; the provider handoff
// is idempotent because SMTP either accepts the message or the retry is a new
// attempt the operator can inspect.
func (s *Store) ClaimEmail(ctx context.Context, providerName string) (Email, bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Email{}, false, err
	}
	defer tx.Rollback(ctx)
	var emailID, priorStatus, projectID string
	err = tx.QueryRow(ctx, `
		SELECT id, status, project_id FROM emails
		WHERE (status = 'queued' AND next_attempt_at <= now())
		   OR (status = 'scheduled' AND scheduled_at <= now())
		   OR (status = 'sending' AND updated_at < now() - interval '2 minutes')
		ORDER BY next_attempt_at, created_at
		LIMIT 1
		FOR UPDATE SKIP LOCKED`,
	).Scan(&emailID, &priorStatus, &projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Email{}, false, nil
	}
	if err != nil {
		return Email{}, false, fmt.Errorf("claim email: %w", err)
	}
	if priorStatus == "scheduled" {
		if _, err := insertEventTx(ctx, tx, projectID, "email.queued", "email", emailID, map[string]any{
			"detail": "The scheduled time arrived and the email entered the outbox",
		}); err != nil {
			return Email{}, false, err
		}
	}
	var attempt int
	if err := tx.QueryRow(ctx, `
		UPDATE emails SET status = 'sending', attempts = attempts + 1, updated_at = now()
		WHERE id = $1 RETURNING project_id, attempts`, emailID).Scan(&projectID, &attempt); err != nil {
		return Email{}, false, fmt.Errorf("mark sending: %w", err)
	}
	ev, err := insertEventTx(ctx, tx, projectID, "email.attempted", "email", emailID, map[string]any{
		"detail":   fmt.Sprintf("Provider handoff attempt %d claimed", attempt),
		"attempt":  attempt,
		"provider": providerName,
	})
	if err != nil {
		return Email{}, false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE emails SET last_event_at = $2 WHERE id = $1`, emailID, ev.CreatedAt); err != nil {
		return Email{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Email{}, false, err
	}
	e, err := scanEmail(s.db.QueryRow(ctx, `SELECT `+emailColumns+` FROM emails WHERE id = $1`, emailID))
	if err != nil {
		return Email{}, false, fmt.Errorf("read claimed email: %w", err)
	}
	e.Recipients, err = s.emailRecipients(ctx, emailID)
	return e, true, err
}

func transitionEmail(ctx context.Context, s *Store, emailID, status, detail, response string, provider, providerMessageID *string, nextAttempt *time.Time) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var projectID string
	if nextAttempt != nil {
		err = tx.QueryRow(ctx, `
			UPDATE emails SET status = $2, last_error = $3, next_attempt_at = $4, updated_at = now()
			WHERE id = $1 RETURNING project_id`, emailID, status, response, *nextAttempt,
		).Scan(&projectID)
	} else if status == "sent" {
		err = tx.QueryRow(ctx, `
			UPDATE emails SET status = $2, provider = $3, provider_message_id = $4, sent_at = now(), updated_at = now(), last_error = NULL
			WHERE id = $1 RETURNING project_id`, emailID, status, provider, providerMessageID,
		).Scan(&projectID)
	} else {
		err = tx.QueryRow(ctx, `
			UPDATE emails SET status = $2, last_error = $3, updated_at = now()
			WHERE id = $1 RETURNING project_id`, emailID, status, response,
		).Scan(&projectID)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("transition email: %w", err)
	}
	typ := "email." + status
	ev, err := insertEventTx(ctx, tx, projectID, typ, "email", emailID, map[string]any{
		"detail": detail, "response": response, "provider": provider,
	})
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE emails SET last_event_at = $2 WHERE id = $1`, emailID, ev.CreatedAt); err != nil {
		return err
	}
	if status == "sent" {
		if _, err := tx.Exec(ctx, `UPDATE email_recipients SET status = 'sent' WHERE email_id = $1 AND status = 'queued'`, emailID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) MarkEmailSent(ctx context.Context, emailID, provider, providerMessageID, response string) error {
	return transitionEmail(ctx, s, emailID, "sent", "The provider accepted the message", response, &provider, &providerMessageID, nil)
}

func (s *Store) MarkEmailFailed(ctx context.Context, emailID, detail, response string) error {
	return transitionEmail(ctx, s, emailID, "failed", detail, response, nil, nil, nil)
}

// MarkEmailProviderFailed records a failed provider handoff with the transport
// that rejected or could not reach the message.
func (s *Store) MarkEmailProviderFailed(ctx context.Context, emailID, provider, detail, response string) error {
	return transitionEmail(ctx, s, emailID, "failed", detail, response, &provider, nil, nil)
}

func (s *Store) MarkEmailSuppressed(ctx context.Context, emailID, detail string) error {
	return transitionEmail(ctx, s, emailID, "suppressed", detail, "", nil, nil, nil)
}

func (s *Store) MarkEmailRetry(ctx context.Context, emailID, provider, response string, next time.Time) error {
	return transitionEmail(ctx, s, emailID, "queued", "The provider could not be reached; herald will retry", response, &provider, nil, &next)
}

// SuppressRecipients marks recipients suppressed after they were queued (for
// example because the suppression arrived while the row waited) and records
// one email.suppressed event per address in the same transaction.
func (s *Store) SuppressRecipients(ctx context.Context, emailID string, hits map[string]Suppression) error {
	if len(hits) == 0 {
		return nil
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var projectID string
	if err := tx.QueryRow(ctx, `SELECT project_id FROM emails WHERE id = $1 FOR UPDATE`, emailID).Scan(&projectID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	var last time.Time
	for address, sup := range hits {
		tag, err := tx.Exec(ctx, `
			UPDATE email_recipients SET status = 'suppressed'
			WHERE email_id = $1 AND lower(address) = lower($2) AND status = 'queued'`, emailID, address)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			continue
		}
		ev, err := insertEventTx(ctx, tx, projectID, "email.suppressed", "email", emailID, map[string]any{
			"detail":    address + " is on the suppression list and was dropped before provider handoff",
			"recipient": address,
			"reason":    sup.Reason,
		})
		if err != nil {
			return err
		}
		last = ev.CreatedAt
	}
	if !last.IsZero() {
		if _, err := tx.Exec(ctx, `UPDATE emails SET last_event_at = $2, updated_at = now() WHERE id = $1`, emailID, last); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
