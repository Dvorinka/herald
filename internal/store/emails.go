package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
	"github.com/Dvorinka/herald/internal/messageid"
)

type Recipient struct {
	Kind    string
	Address string
	Status  string
}

// Attachment is one outbound file part. Content is the decoded bytes.
type Attachment struct {
	Filename    string
	ContentType string
	SizeBytes   int64
	Content     []byte
}

type Email struct {
	ID                string
	MessageID         string
	ProjectID         string
	Status            string
	Mode              string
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
	TemplateID        *string
	TemplateVersion   *int
	Variables         map[string]string
	// TopicID is the subscription topic the send belongs to, when it
	// carried one. No FK by design (snapshot at acceptance).
	TopicID     *string
	Attachments []Attachment
	// IdempotencyKey is the send key recorded for this email, when the
	// send carried one and it has not expired. Detail reads only.
	IdempotencyKey *string
	// APIKeyID is the key that sent this email (null for session sends and
	// pre-migration rows). APIKeyName is resolved on detail reads only.
	APIKeyID   *string
	APIKeyName *string
	// BodyRetentionDays is the project's outbound retention window at read
	// time and BodyPresent reports whether html/text are still stored (the
	// sweeper nulls both). Detail reads only.
	BodyRetentionDays int
	BodyPresent       bool
	// Bounce is the latest email.bounced feedback fact, derived at read
	// from the event log. Detail reads only; nil when never bounced.
	Bounce *Bounce
	// RawMIME is a complete RFC 822 message to hand to the provider
	// verbatim instead of rebuilding one from the fields above. Only
	// forwarded inbound copies carry it (the original bytes, so the
	// original DKIM signature still verifies); nil for ordinary sends.
	// Loaded on the claim path only, never on list/detail reads.
	RawMIME []byte
	// FastPathClaim is in-memory claim metadata (never persisted):
	// true when this row was picked by the bounded fast-path claim,
	// which applies no direct per-destination caps/fairness. The
	// worker uses it to requeue, untouched, an email whose routing
	// has become direct since the claim, so the next direct-aware
	// claim enforces the caps.
	FastPathClaim bool
}

// Bounce is the classified bounce fact carried on the email detail read.
type Bounce struct {
	Type       string // hard | soft
	SMTPCode   string
	Diagnostic string
	Suppressed bool
}

type CreateEmailInput struct {
	ProjectID            string
	Mode                 string // "test" for a test-mode send; anything else is live
	Sender               string
	MessageID            string // optional caller-supplied RFC 5322 Message-ID; empty derives one from the email id
	Subject              string
	HTML                 *string
	Text                 *string
	ReplyTo              *string
	Headers              map[string]string
	Tags                 map[string]string
	To                   []string
	CC                   []string
	BCC                  []string
	ScheduledAt          *time.Time
	Attachments          []Attachment
	IdempotencyKey       string
	IdempotencyTransport string // "http" (default) or "smtp"
	BodyHash             []byte
	Dropped              map[string]Suppression
	// Template snapshot: the rendered content above already carries the
	// result; these record where it came from. No FK by design.
	TemplateID      *string
	TemplateVersion *int
	Variables       map[string]string
	TopicID         *string
	// APIKeyID is the sending key's row id; empty stores NULL (session
	// sends, store-level callers that carry no key identity).
	APIKeyID string
	// ActorUserID is the dashboard user behind a session send; empty
	// stores NULL. Snapshotted onto the acceptance events (queued,
	// scheduled, suppressed) so the timeline names who sent.
	ActorUserID string
	// SimulatedOutcome, when set, makes this a sandbox simulation: Mode must
	// be "test", the email lands in the outcome's terminal status and the
	// matching provider-style events are emitted with simulated=true. No
	// provider handoff, suppression write or outbox claim happens.
	SimulatedOutcome string
	// RawMIME, when set, is stored verbatim and sent as-is by the
	// outbox (see Email.RawMIME). Callers still set Sender, Subject
	// and recipients so the row reads like any other outbound email.
	RawMIME []byte
}

func (s *Store) scanEmail(row pgx.Row) (Email, error) {
	var e Email
	var headersRaw, tagsRaw, varsRaw []byte
	err := row.Scan(
		&e.ID, &e.MessageID, &e.ProjectID, &e.Status, &e.Sender, &e.Subject, &e.HTML, &e.Text, &e.ReplyTo,
		&headersRaw, &tagsRaw, &e.Provider, &e.ProviderMessageID, &e.Attempts, &e.NextAttemptAt,
		&e.ScheduledAt, &e.LastError, &e.CreatedAt, &e.UpdatedAt, &e.SentAt, &e.LastEventAt,
		&e.TemplateID, &e.TemplateVersion, &varsRaw, &e.APIKeyID, &e.Mode, &e.TopicID,
	)
	if err != nil {
		return Email{}, err
	}
	if e.HTML != nil {
		v, err := s.openBodyText(e.ProjectID, "email_html", *e.HTML)
		if err != nil {
			return Email{}, err
		}
		e.HTML = &v
	}
	if e.Text != nil {
		v, err := s.openBodyText(e.ProjectID, "email_text", *e.Text)
		if err != nil {
			return Email{}, err
		}
		e.Text = &v
	}
	e.Headers = map[string]string{}
	e.Tags = map[string]string{}
	e.Variables = map[string]string{}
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
	if len(varsRaw) > 0 {
		if err := json.Unmarshal(varsRaw, &e.Variables); err != nil {
			return Email{}, fmt.Errorf("email variables json: %w", err)
		}
	}
	return e, nil
}

const emailColumns = `id, message_id, project_id, status, sender, subject, html, text, reply_to, headers, tags,
	provider, provider_message_id, attempts, next_attempt_at, scheduled_at, last_error,
	created_at, updated_at, sent_at, last_event_at, template_id, template_version, variables, api_key_id, mode, topic_id`

// emailListColumns is emailColumns without the html/text bodies: no list
// surface (the /v1 list, the Resend list, search) returns them, so paging a
// page of summaries must not pull every body blob off the wire. The NULLs
// keep scanEmail's shape, so listed rows simply carry no bodies.
const emailListColumns = `id, message_id, project_id, status, sender, subject, NULL::text, NULL::text, reply_to, headers, tags,
	provider, provider_message_id, attempts, next_attempt_at, scheduled_at, last_error,
	created_at, updated_at, sent_at, last_event_at, template_id, template_version, variables, api_key_id, mode, topic_id`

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

// DomainSendingByName is the lightweight sender-domain gate read: only the
// stored name, verification status and sending flag, never the domain row's
// key material (DomainByName pulls the encrypted DKIM private key on every
// send). found is false for an unregistered or foreign domain.
func (s *Store) DomainSendingByName(ctx context.Context, projectID, name string) (storedName, status string, sending, found bool, err error) {
	err = s.db.QueryRow(ctx, `
		SELECT name, status, sending FROM domains
		WHERE project_id = $1 AND lower(name) = lower($2)`, projectID, name,
	).Scan(&storedName, &status, &sending)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, false, nil
	}
	if err != nil {
		return "", "", false, false, fmt.Errorf("read sender domain: %w", err)
	}
	return storedName, status, sending, true, nil
}

// FindInboundBySHA is the exact-duplicate preflight for inbound ingest: it
// lets Accept skip the shifted-copy dedupe fingerprint on a byte-identical
// retry. StoreInboundRawRouted re-checks exactly inside its own flow, so a
// copy that lands between this probe and the store still dedupes there.
func (s *Store) FindInboundBySHA(ctx context.Context, projectID string, sha []byte) (InboundMessage, bool, error) {
	m, err := s.inboundExact(ctx, projectID, sha)
	if errors.Is(err, ErrNotFound) {
		return InboundMessage{}, false, nil
	}
	if err != nil {
		return InboundMessage{}, false, err
	}
	return m, true, nil
}

// recipientGroups flattens a send's to/cc/bcc lists into parallel kind and
// address arrays (fixed to, cc, bcc order) for the one-statement bulk
// recipient insert in createEmailTx.
func recipientGroups(to, cc, bcc []string) (kinds, addresses []string) {
	for _, group := range []struct {
		kind      string
		addresses []string
	}{{"to", to}, {"cc", cc}, {"bcc", bcc}} {
		for _, a := range group.addresses {
			kinds = append(kinds, group.kind)
			addresses = append(addresses, a)
		}
	}
	return kinds, addresses
}

func (s *Store) emailByIDTx(ctx context.Context, tx pgx.Tx, projectID, emailID string) (Email, error) {
	e, err := s.scanEmail(tx.QueryRow(ctx, `SELECT `+emailColumns+` FROM emails WHERE project_id = $1 AND id = $2`, projectID, emailID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Email{}, ErrNotFound
	}
	if err != nil {
		return Email{}, fmt.Errorf("read email: %w", err)
	}
	return e, nil
}

func idempotencyNamespace(transport, mode string) (string, string) {
	if transport != "smtp" {
		transport = "http"
	}
	if mode != "test" {
		mode = "live"
	}
	return transport, mode
}

func (s *Store) idempotentEmailTx(ctx context.Context, tx pgx.Tx, projectID, transport, mode, key string, bodyHash []byte) (Email, bool, error) {
	transport, mode = idempotencyNamespace(transport, mode)
	// Single-key expiry only: an expired row for this key is deleted so
	// the key is re-usable below, while the retention sweep (through the
	// expires_at index) clears the rest. The old project-wide DELETE made
	// every keyed send pay for other keys' garbage.
	if _, err := tx.Exec(ctx, `DELETE FROM idempotency_keys WHERE project_id = $1 AND transport = $2 AND mode = $3 AND key = $4 AND expires_at <= now()`, projectID, transport, mode, key); err != nil {
		return Email{}, false, fmt.Errorf("sweep idempotency keys: %w", err)
	}
	var priorID string
	var priorHash []byte
	err := tx.QueryRow(ctx, `
		SELECT email_id, body_hash FROM idempotency_keys
		WHERE project_id = $1 AND transport = $2 AND mode = $3 AND key = $4`,
		projectID, transport, mode, key,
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
//
// The pre-check is a read-only SELECT, not a transaction: expired keys are
// excluded by the expires_at predicate here, and the create transaction
// still sweeps expired rows before inserting, so an expired key reads as
// absent and is then re-usable exactly as before. Skipping the old
// BEGIN/DELETE/COMMIT per pre-check removes a committing transaction from
// every keyed send's accept path.
func (s *Store) FindIdempotentEmail(ctx context.Context, projectID, key string, bodyHash []byte) (Email, bool, error) {
	return s.FindIdempotentEmailScoped(ctx, projectID, "http", "live", key, bodyHash)
}

func (s *Store) FindIdempotentEmailScoped(ctx context.Context, projectID, transport, mode, key string, bodyHash []byte) (Email, bool, error) {
	if key == "" {
		return Email{}, false, nil
	}
	transport, mode = idempotencyNamespace(transport, mode)
	var priorID string
	var priorHash []byte
	err := s.db.QueryRow(ctx, `
		SELECT email_id, body_hash FROM idempotency_keys
		WHERE project_id = $1 AND transport = $2 AND mode = $3 AND key = $4 AND expires_at > now()`,
		projectID, transport, mode, key,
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
	e, err := s.scanEmail(s.db.QueryRow(ctx, `SELECT `+emailColumns+` FROM emails WHERE project_id = $1 AND id = $2`, projectID, priorID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Email{}, false, ErrNotFound
	}
	if err != nil {
		return Email{}, false, fmt.Errorf("read email: %w", err)
	}
	e.Recipients, err = s.emailRecipients(ctx, e.ID)
	return e, true, err
}

// errIdempotencyRace means the idempotency-key unique constraint decided a
// race against a concurrent send. Callers roll back (the single-send path
// reads the winner; the batch path re-reads inside its savepoint).
var errIdempotencyRace = errors.New("idempotency key race")

// createEmailTx inserts one email inside tx: idempotency check, row,
// recipients, first events and idempotency key. It never commits; the
// caller owns the transaction (and any savepoints).
func (s *Store) createEmailTx(ctx context.Context, tx pgx.Tx, in CreateEmailInput) (Email, bool, error) {
	transport, mode := idempotencyNamespace(in.IdempotencyTransport, in.Mode)
	if in.IdempotencyKey != "" {
		existing, found, err := s.idempotentEmailTx(ctx, tx, in.ProjectID, transport, mode, in.IdempotencyKey, in.BodyHash)
		if err != nil {
			return Email{}, false, err
		}
		if found {
			return existing, true, nil
		}
	}

	status := "queued"
	if mode == "test" {
		status = "test"
	}
	if in.SimulatedOutcome != "" {
		simStatus, simEvents, ok := SimulatedOutcomePlan(in.SimulatedOutcome)
		if !ok || mode != "test" {
			return Email{}, false, fmt.Errorf("invalid simulated outcome %q for mode %q", in.SimulatedOutcome, in.Mode)
		}
		_ = simEvents
		status = simStatus
	}
	if in.SimulatedOutcome == "" && status == "queued" && in.ScheduledAt != nil && in.ScheduledAt.After(time.Now()) {
		status = "scheduled"
	}
	if len(in.To)+len(in.CC)+len(in.BCC) == 0 {
		status = "suppressed"
	}
	emailID := id.New("em")
	messageID := in.MessageID
	if messageID != "" && !messageid.Valid(messageID) {
		return Email{}, false, fmt.Errorf("invalid message id")
	}
	if messageID == "" {
		messageID = messageid.New(emailID, in.Sender)
	}
	e := Email{
		ID: emailID, MessageID: messageID, ProjectID: in.ProjectID, Status: status, Mode: mode, Sender: in.Sender, Subject: in.Subject,
		HTML: in.HTML, Text: in.Text, ReplyTo: in.ReplyTo, Headers: in.Headers, Tags: in.Tags,
		ScheduledAt: in.ScheduledAt, RawMIME: in.RawMIME,
	}
	if e.Headers == nil {
		e.Headers = map[string]string{}
	}
	if e.Tags == nil {
		e.Tags = map[string]string{}
	}
	e.TemplateID, e.TemplateVersion, e.Variables = in.TemplateID, in.TemplateVersion, in.Variables
	e.TopicID = in.TopicID
	if e.Variables == nil {
		e.Variables = map[string]string{}
	}
	if in.APIKeyID != "" {
		e.APIKeyID = &in.APIKeyID
	}
	// Empty maps are the common case on the accept path; skip json.Marshal
	// entirely for them and reuse a pre-computed "{}" string. This avoids
	// three marshal calls plus three []byte->string conversions per send.
	const emptyJSON = "{}"
	headersRaw := emptyJSON
	if len(e.Headers) > 0 {
		b, _ := json.Marshal(e.Headers)
		headersRaw = string(b)
	}
	tagsRaw := emptyJSON
	if len(e.Tags) > 0 {
		b, _ := json.Marshal(e.Tags)
		tagsRaw = string(b)
	}
	varsRaw := emptyJSON
	if len(e.Variables) > 0 {
		b, _ := json.Marshal(e.Variables)
		varsRaw = string(b)
	}
	// last_event_at starts at now(): this transaction's first event is
	// always inserted below, and Postgres now() is the transaction start
	// time, so every event row in this transaction carries exactly this
	// value as created_at. Setting it here saves the follow-up UPDATE the
	// old code needed to stamp the first event's time after the fact.
	storedHTML, storedText, storedRawMIME, err := s.sealEmailBodies(ctx, e.ProjectID, e.HTML, e.Text, e.RawMIME)
	if err != nil {
		return Email{}, false, err
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO emails (id, message_id, project_id, status, sender, subject, html, text, reply_to, headers, tags, scheduled_at, template_id, template_version, variables, api_key_id, mode, topic_id, raw_mime, last_event_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, now())
		RETURNING created_at, updated_at, next_attempt_at`,
		e.ID, e.MessageID, e.ProjectID, e.Status, e.Sender, e.Subject, storedHTML, storedText, e.ReplyTo, headersRaw, tagsRaw, e.ScheduledAt, e.TemplateID, e.TemplateVersion, varsRaw, e.APIKeyID, e.Mode, e.TopicID, storedRawMIME,
	).Scan(&e.CreatedAt, &e.UpdatedAt, &e.NextAttemptAt)
	if err != nil {
		if isUniqueConstraint(err, "emails_project_message_id") {
			return Email{}, false, ErrMessageIDExists
		}
		return Email{}, false, fmt.Errorf("insert email: %w", err)
	}
	kinds, addresses := recipientGroups(in.To, in.CC, in.BCC)
	for i, address := range addresses {
		e.Recipients = append(e.Recipients, Recipient{Kind: kinds[i], Address: address, Status: "queued"})
	}

	// Object-storage mode puts attachment bytes before their rows commit; a
	// rolled-back send deletes them again (see the cleanup defer).
	var putKeys []string
	committed := false
	defer func() {
		if !committed {
			for _, key := range putKeys {
				_ = s.blobs.Delete(context.WithoutCancel(ctx), key)
			}
		}
	}()
	// ponytail: bounded parallel puts (4 at a time); independent object
	// stores get bandwidth overlap without unbounded fan-out.
	if s.blobs != nil {
		keys, err := s.putAttachmentBlobs(ctx, in.ProjectID, e.ID, in.Attachments)
		putKeys = keys
		if err != nil {
			return Email{}, false, err
		}
	}
	// Recipients (all kinds, one bulk statement) and attachment rows are
	// independent writes known up front, so they go out as one pgx.Batch
	// instead of a round trip each. The events below stay sequential:
	// each one fans out to webhook deliveries inside insertEventActorTx,
	// and that ordering/payload must not change.
	if len(addresses) > 0 || len(in.Attachments) > 0 {
		batch := &pgx.Batch{}
		if len(addresses) > 0 {
			batch.Queue(`
				INSERT INTO email_recipients (email_id, kind, address)
				SELECT $1, t.kind, t.address FROM unnest($2::text[], $3::text[]) AS t(kind, address)`,
				e.ID, kinds, addresses)
		}
		for i, a := range in.Attachments {
			var contentParam, keyParam any = a.Content, nil
			if s.blobs != nil {
				contentParam, keyParam = nil, putKeys[i]
			}
			batch.Queue(`INSERT INTO email_attachments (email_id, position, filename, content_type, size_bytes, content, content_key) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
				e.ID, i, a.Filename, a.ContentType, len(a.Content), contentParam, keyParam)
			e.Attachments = append(e.Attachments, Attachment{Filename: a.Filename, ContentType: a.ContentType, SizeBytes: int64(len(a.Content)), Content: a.Content})
		}
		br := tx.SendBatch(ctx, batch)
		if len(addresses) > 0 {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return Email{}, false, fmt.Errorf("insert recipient: %w", err)
			}
		}
		for range in.Attachments {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return Email{}, false, fmt.Errorf("insert attachment: %w", err)
			}
		}
		if err := br.Close(); err != nil {
			return Email{}, false, fmt.Errorf("insert email attachments: %w", err)
		}
	}

	eventType := "email.queued"
	detail := "Accepted by the API"
	if in.SimulatedOutcome != "" {
		eventType = "email.test"
		detail = "Sandbox simulation accepted; outcome " + in.SimulatedOutcome + "; no provider was called"
	} else if status == "scheduled" {
		eventType = "email.scheduled"
		detail = "Scheduled by the API"
	}
	if in.SimulatedOutcome == "" && status == "test" {
		eventType = "email.test"
		detail = "Accepted with a test-mode key; recorded in the sandbox and never handed to a provider"
	}
	if in.SimulatedOutcome == "" && status == "suppressed" {
		eventType = "email.suppressed"
		detail = "Every recipient is on the suppression list; the provider was never called"
	}
	actor := EventActor{APIKeyID: in.APIKeyID, UserID: in.ActorUserID}
	firstData := map[string]any{"detail": detail, "message_id": e.MessageID}
	if len(e.Tags) > 0 {
		firstData["tags"] = e.Tags
	}
	if in.SimulatedOutcome != "" {
		firstData["simulated"] = true
		firstData["outcome"] = in.SimulatedOutcome
	}
	first, err := insertEventActorTx(ctx, tx, in.ProjectID, eventType, "email", e.ID, firstData, actor)
	if err != nil {
		return Email{}, false, err
	}
	last := first.CreatedAt
	if in.SimulatedOutcome != "" {
		_, simEvents, _ := SimulatedOutcomePlan(in.SimulatedOutcome)
		for _, ev := range simEvents {
			row, err := insertEventActorTx(ctx, tx, in.ProjectID, ev.Type, "email", e.ID, map[string]any{
				"detail": ev.Detail, "message_id": e.MessageID, "simulated": true, "outcome": in.SimulatedOutcome,
			}, actor)
			if err != nil {
				return Email{}, false, err
			}
			last = row.CreatedAt
		}
		if _, err := tx.Exec(ctx, `UPDATE email_recipients SET status = $2 WHERE email_id = $1`, e.ID, status); err != nil {
			return Email{}, false, fmt.Errorf("update simulated recipient status: %w", err)
		}
	}
	for address, sup := range in.Dropped {
		dropData := map[string]any{
			"detail":     address + " is on the suppression list and was dropped before provider handoff",
			"recipient":  address,
			"reason":     sup.Reason,
			"message_id": e.MessageID,
		}
		if len(e.Tags) > 0 {
			dropData["tags"] = e.Tags
		}
		ev, err := insertEventActorTx(ctx, tx, in.ProjectID, "email.suppressed", "email", e.ID, dropData, actor)
		if err != nil {
			return Email{}, false, err
		}
		last = ev.CreatedAt
	}
	e.LastEventAt = &last

	if in.IdempotencyKey != "" {
		if _, err := tx.Exec(ctx, `
			INSERT INTO idempotency_keys (project_id, transport, mode, key, body_hash, email_id, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, now() + interval '24 hours')`,
			in.ProjectID, transport, mode, in.IdempotencyKey, in.BodyHash, e.ID); err != nil {
			if !isUniqueViolation(err) {
				return Email{}, false, fmt.Errorf("store idempotency key: %w", err)
			}
			// Two identical requests can race past the first SELECT. The unique
			// key is the arbiter; the caller answers with the winner.
			return Email{}, false, errIdempotencyRace
		}
	}
	committed = true
	return e, false, nil
}

// CreateEmail inserts the outbound row, its recipients, its idempotency key
// and its first events in one transaction. The row exists before any provider
// attempt, as the outbox requires.
func (s *Store) CreateEmail(ctx context.Context, in CreateEmailInput) (Email, bool, error) {
	tryFast := fastEmailEligible(in)
	for {
		tx, err := s.db.Begin(ctx)
		if err != nil {
			return Email{}, false, err
		}
		var e Email
		var duplicate bool
		if tryFast {
			e, duplicate, err = s.createEmailFastTx(ctx, tx, in)
			if errors.Is(err, errFastPathFanout) {
				_ = tx.Rollback(ctx)
				tryFast = false
				continue
			}
		} else {
			e, duplicate, err = s.createEmailTx(ctx, tx, in)
		}
		if errors.Is(err, errIdempotencyRace) || (errors.Is(err, ErrMessageIDExists) && in.IdempotencyKey != "") {
			_ = tx.Rollback(ctx)
			transport, mode := idempotencyNamespace(in.IdempotencyTransport, in.Mode)
			var priorID string
			var priorHash []byte
			qerr := s.db.QueryRow(ctx, `
				SELECT email_id, body_hash FROM idempotency_keys
				WHERE project_id = $1 AND transport = $2 AND mode = $3 AND key = $4`,
				in.ProjectID, transport, mode, in.IdempotencyKey,
			).Scan(&priorID, &priorHash)
			if errors.Is(qerr, pgx.ErrNoRows) && errors.Is(err, ErrMessageIDExists) {
				return Email{}, false, ErrMessageIDExists
			}
			if qerr != nil {
				return Email{}, false, fmt.Errorf("read racing idempotency key: %w", qerr)
			}
			if string(priorHash) != string(in.BodyHash) {
				return Email{}, false, ErrIdempotencyConflict
			}
			existing, err := s.GetEmail(ctx, in.ProjectID, priorID)
			return existing, true, err
		}
		if err != nil {
			_ = tx.Rollback(ctx)
			return Email{}, false, err
		}
		if err := tx.Commit(ctx); err != nil {
			_ = tx.Rollback(ctx)
			return Email{}, false, fmt.Errorf("commit email: %w", err)
		}
		if duplicate {
			e.Recipients, err = s.emailRecipients(ctx, e.ID)
			return e, true, err
		}
		return e, false, nil
	}
}

// CreatedEmail is the per-input outcome of CreateEmailsBatch: exactly one of
// Email (created, or Duplicate of an earlier send) and Err (this item was
// rejected, e.g. ErrIdempotencyConflict) is set.
type CreatedEmail struct {
	Email     Email
	Duplicate bool
	Err       error
}

var ErrOrgQuotaExceeded = errors.New("organization monthly quota exceeded")

// ErrProjectQuotaExceeded means the project's own monthly message limit was
// reached.
var ErrProjectQuotaExceeded = errors.New("project monthly quota exceeded")

// CreateEmailsBatch creates every input in one transaction, each under its
// own savepoint: a rejected item (idempotency conflict, or a lost race
// against a concurrent send) rolls back alone and never blocks its
// neighbours. Any other error aborts the whole batch transaction.
func (s *Store) CreateEmailsBatch(ctx context.Context, inputs []CreateEmailInput, usage, projectUsage OrgMonthlyUsage) ([]CreatedEmail, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	results := make([]CreatedEmail, len(inputs))
	rollbackItem := func() error {
		if _, err := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT batch_item`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `RELEASE SAVEPOINT batch_item`)
		return err
	}
	for i, in := range inputs {
		if _, err := tx.Exec(ctx, `SAVEPOINT batch_item`); err != nil {
			return nil, err
		}
		e, duplicate, err := s.createEmailTx(ctx, tx, in)
		switch {
		case errors.Is(err, ErrIdempotencyConflict), errors.Is(err, ErrMessageIDExists) && in.IdempotencyKey == "":
			if rerr := rollbackItem(); rerr != nil {
				return nil, rerr
			}
			results[i] = CreatedEmail{Err: err}
		case errors.Is(err, errIdempotencyRace), errors.Is(err, ErrMessageIDExists):
			if rerr := rollbackItem(); rerr != nil {
				return nil, rerr
			}
			transport, mode := idempotencyNamespace(in.IdempotencyTransport, in.Mode)
			prior, found, rerr := s.idempotentEmailTx(ctx, tx, in.ProjectID, transport, mode, in.IdempotencyKey, in.BodyHash)
			if errors.Is(rerr, ErrIdempotencyConflict) {
				results[i] = CreatedEmail{Err: rerr}
				continue
			}
			if rerr != nil {
				return nil, rerr
			}
			if !found && errors.Is(err, ErrMessageIDExists) {
				results[i] = CreatedEmail{Err: err}
				continue
			}
			if !found {
				return nil, fmt.Errorf("idempotency race for key %q: winner not visible", in.IdempotencyKey)
			}
			results[i] = CreatedEmail{Email: prior, Duplicate: true}
		case err != nil:
			return nil, err
		default:
			if _, err := tx.Exec(ctx, `RELEASE SAVEPOINT batch_item`); err != nil {
				return nil, err
			}
			// Count only new rows. Replays and rejected slots consume no quota.
			if !duplicate {
				if usage.Limit != nil {
					usage.Used++
					if usage.Used > *usage.Limit {
						return nil, ErrOrgQuotaExceeded
					}
				}
				if projectUsage.Limit != nil {
					projectUsage.Used++
					if projectUsage.Used > *projectUsage.Limit {
						return nil, ErrProjectQuotaExceeded
					}
				}
			}
			results[i] = CreatedEmail{Email: e, Duplicate: duplicate}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit email batch: %w", err)
	}
	return results, nil
}

// attachmentBlobKey is the object key for one outbound attachment body.
// ponytail: 4 concurrent attachment puts; raise only if object-store
// latency dominates accept p99 across all channels.
const attachmentBlobPutConcurrency = 4

// putAttachmentBlobs uploads every attachment content to object storage
// with bounded parallelism, waits for all goroutines, and returns keys in
// attachment index order plus the lowest-index error (deterministic when
// several puts fail). All attempted keys are returned so the caller's
// rollback cleanup can delete every object that may have been written.
func (s *Store) putAttachmentBlobs(ctx context.Context, projectID, emailID string, atts []Attachment) ([]string, error) {
	keys := make([]string, len(atts))
	for i := range atts {
		keys[i] = attachmentBlobKey(projectID, emailID, i)
	}
	if len(atts) == 0 || s.blobs == nil {
		return keys, nil
	}
	errs := make([]error, len(atts))
	sem := make(chan struct{}, attachmentBlobPutConcurrency)
	var wg sync.WaitGroup
	for i := range atts {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			errs[i] = s.blobs.Put(ctx, keys[i], atts[i].Content)
		}(i)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return keys, fmt.Errorf("store attachment object: %w", err)
		}
	}
	return keys, nil
}

func attachmentBlobKey(projectID, emailID string, position int) string {
	return fmt.Sprintf("emails/%s/%s/attachments/%d", projectID, emailID, position)
}

func (s *Store) emailAttachments(ctx context.Context, emailID string) ([]Attachment, error) {
	rows, err := s.db.Query(ctx, `SELECT filename, content_type, size_bytes, content, content_key FROM email_attachments WHERE email_id = $1 ORDER BY position`, emailID)
	if err != nil {
		return nil, fmt.Errorf("email attachments: %w", err)
	}
	defer rows.Close()
	var out []Attachment
	var keys []*string
	for rows.Next() {
		var a Attachment
		var key *string
		if err := rows.Scan(&a.Filename, &a.ContentType, &a.SizeBytes, &a.Content, &key); err != nil {
			return nil, fmt.Errorf("scan attachment: %w", err)
		}
		out = append(out, a)
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, key := range keys {
		if key == nil {
			continue
		}
		if s.blobs == nil {
			return nil, ErrBlobUnavailable
		}
		data, err := s.blobs.Get(ctx, *key)
		if err != nil {
			return nil, fmt.Errorf("read attachment object: %w", err)
		}
		if int64(len(data)) != out[i].SizeBytes {
			return nil, fmt.Errorf("read attachment object: size mismatch for %s", *key)
		}
		out[i].Content = data
	}
	return out, nil
}

// GetEmailAttachment returns one stored outbound attachment by its
// zero-based position in the email's attachment order (the detail read's
// attachments[].index). Unknown email, foreign project, or out-of-range
// position all surface as ErrNotFound.
func (s *Store) GetEmailAttachment(ctx context.Context, projectID, emailID string, position int) (Attachment, error) {
	var a Attachment
	var key *string
	err := s.db.QueryRow(ctx, `SELECT a.filename, a.content_type, a.size_bytes, a.content, a.content_key
		FROM email_attachments a JOIN emails e ON e.id = a.email_id
		WHERE e.project_id = $1 AND a.email_id = $2 AND a.position = $3`, projectID, emailID, position).
		Scan(&a.Filename, &a.ContentType, &a.SizeBytes, &a.Content, &key)
	if errors.Is(err, pgx.ErrNoRows) {
		return Attachment{}, ErrNotFound
	}
	if err != nil {
		return Attachment{}, fmt.Errorf("read email attachment: %w", err)
	}
	if key != nil {
		if s.blobs == nil {
			return Attachment{}, ErrBlobUnavailable
		}
		data, err := s.blobs.Get(ctx, *key)
		if err != nil {
			return Attachment{}, fmt.Errorf("read attachment object: %w", err)
		}
		if int64(len(data)) != a.SizeBytes {
			return Attachment{}, fmt.Errorf("read attachment object: size mismatch for %s", *key)
		}
		a.Content = data
	}
	return a, nil
}

func (s *Store) GetEmail(ctx context.Context, projectID, emailID string) (Email, error) {
	e, err := s.scanEmail(s.db.QueryRow(ctx, `SELECT `+emailColumns+` FROM emails WHERE project_id = $1 AND id = $2`, projectID, emailID))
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
	e.Attachments, err = s.emailAttachments(ctx, emailID)
	if err != nil {
		return Email{}, err
	}
	var idemKey string
	err = s.db.QueryRow(ctx, `SELECT key FROM idempotency_keys WHERE project_id = $1 AND email_id = $2 LIMIT 1`, projectID, emailID).Scan(&idemKey)
	if err == nil {
		e.IdempotencyKey = &idemKey
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return Email{}, fmt.Errorf("read idempotency key: %w", err)
	}
	if e.APIKeyID != nil {
		var keyName string
		err = s.db.QueryRow(ctx, `SELECT name FROM api_keys WHERE project_id = $1 AND id = $2`, projectID, *e.APIKeyID).Scan(&keyName)
		if err == nil {
			e.APIKeyName = &keyName
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return Email{}, fmt.Errorf("read sending api key name: %w", err)
		}
	}
	retention, err := s.GetRetention(ctx, projectID)
	if err != nil {
		return Email{}, fmt.Errorf("read retention: %w", err)
	}
	e.BodyRetentionDays = retention.OutboundDays
	e.BodyPresent = e.HTML != nil || e.Text != nil
	e.Bounce, err = s.latestBounce(ctx, projectID, emailID)
	if err != nil {
		return Email{}, err
	}
	return e, nil
}

// latestBounce derives the bounce fact from the newest email.bounced event.
// Type follows the recorded bounce_class (block counts as hard); an unknown
// class falls back to the SMTP status prefix, and is omitted when neither
// says. Suppressed reports a live bounce suppression for the recipient the
// feedback named.
func (s *Store) latestBounce(ctx context.Context, projectID, emailID string) (*Bounce, error) {
	var raw []byte
	err := s.db.QueryRow(ctx, `SELECT data FROM events WHERE project_id = $1 AND subject_type = 'email' AND subject_id = $2 AND type = 'email.bounced' ORDER BY created_at DESC, id DESC LIMIT 1`, projectID, emailID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read latest bounce: %w", err)
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("read latest bounce data: %w", err)
	}
	str := func(k string) string {
		if v, ok := data[k].(string); ok {
			return v
		}
		return ""
	}
	code := str("smtp_status")
	if code == "" {
		code = str("dsn_status")
	}
	var typ string
	switch str("bounce_class") {
	case "hard", "block":
		typ = "hard"
	case "soft":
		typ = "soft"
	default:
		switch {
		case len(code) > 0 && code[0] == '4':
			typ = "soft"
		case len(code) > 0 && code[0] == '5':
			typ = "hard"
		}
	}
	if typ == "" {
		return nil, nil
	}
	b := &Bounce{Type: typ, SMTPCode: code, Diagnostic: str("diagnostic")}
	if recipient := str("recipient"); recipient != "" {
		var n int
		err := s.db.QueryRow(ctx, `SELECT count(*) FROM suppressions WHERE project_id = $1 AND type = 'bounce' AND lower(address) = lower($2)`, projectID, recipient).Scan(&n)
		if err != nil {
			return nil, fmt.Errorf("read bounce suppression: %w", err)
		}
		b.Suppressed = n > 0
	}
	return b, nil
}

// ClearTestEmails hard-deletes every test-mode email in the project (the
// sandbox). Recipients, idempotency records and attachment rows cascade
// with their email; in object-storage mode the attachment objects are
// deleted too, once the rows are gone. Event rows deliberately survive as
// the audit log. Returns how many emails were deleted.
func (s *Store) ClearTestEmails(ctx context.Context, projectID string) (int64, error) {
	var keys []string
	if s.blobs != nil {
		rows, err := s.db.Query(ctx, `SELECT a.content_key FROM email_attachments a
			JOIN emails e ON e.id = a.email_id
			WHERE e.project_id = $1 AND e.mode = 'test' AND a.content_key IS NOT NULL`, projectID)
		if err != nil {
			return 0, fmt.Errorf("list sandbox attachment objects: %w", err)
		}
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err != nil {
				rows.Close()
				return 0, fmt.Errorf("list sandbox attachment objects: %w", err)
			}
			keys = append(keys, key)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return 0, fmt.Errorf("list sandbox attachment objects: %w", err)
		}
		rows.Close()
	}
	tag, err := s.db.Exec(ctx, `DELETE FROM emails WHERE project_id = $1 AND mode = 'test'`, projectID)
	if err != nil {
		return 0, fmt.Errorf("clear test emails: %w", err)
	}
	// Best-effort, like the create rollback cleanup: the rows are already
	// gone, so a failed object delete must not fail the clear.
	for _, key := range keys {
		_ = s.blobs.Delete(context.WithoutCancel(ctx), key)
	}
	return tag.RowsAffected(), nil
}

// Mode is "test" for the sandbox inbox; empty or "live" lists live mail only.
// EmailFilter carries the exact email-list filters plus the free-text q.
func (s *Store) ClaimEmail(ctx context.Context, providerName string) (Email, bool, error) {
	batch, err := s.ClaimEmails(ctx, providerName, 1)
	if err != nil {
		return Email{}, false, err
	}
	if len(batch) == 0 {
		return Email{}, false, nil
	}
	return batch[0], true, nil
}

// ClaimEmails atomically moves up to limit due outbound rows to sending
// in one transaction and returns them in claim order (the order repeated
// ClaimEmail calls would have taken them). limit below 1 is treated as 1.
//
// Selection is one recursive statement: each step picks the next row by
// exactly the single-claim rules above — broadcast priority, direct
// fairness, direct per-destination cap, FIFO — with the in-flight count
// for a candidate augmented by the direct rows already picked earlier in
// this batch, so a batch can neither exceed the cap counting other
// workers' committed in-flight sends or its own earlier picks, nor
// reorder around them. Every step uses FOR UPDATE SKIP LOCKED, so
// concurrent claimers never take the same row. Rows picked here are
// still queued/scheduled/stale in the database until the batch update
// below, so the pre-existing in-flight subquery never double-counts a
// pick; the picked-so-far term supplies that half. The sending update,
// the per-row scheduled/attempted events (with their webhook fan-out,
// via the same insertEventTx the single claim used) and the
// last_event_at updates then commit together: one commit per batch
// instead of one per email. The claimed emails (recipients,
// attachments, raw MIME) are read back with one query each, after the
// commit, as the single claim has always read them. A read failure after
// the commit returns the error without the batch; the rows stay in
// 'sending' and become claimable again through the two-minute lease,
// exactly as a crashed claim did.
func (s *Store) ClaimEmails(ctx context.Context, providerName string, limit int) ([]Email, error) {
	if limit < 1 {
		limit = 1
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	type pickedRow struct {
		id           string
		priorStatus  string
		projectID    string
		messageID    string
		providerID   string
		providerType string
		rawMIME      []byte
		hasRaw       bool
	}
	// Materialized due set (ROADMAP 7.4): the due rows, their effective
	// provider type, destination domains and the fresh-sending in-flight
	// count per row are computed ONCE, then the recursive picks walk only
	// that materialized set instead of re-scanning emails + recipients +
	// provider joins (with a per-candidate in-flight subquery) on every
	// pick. Semantics are unchanged: same broadcast/fairness/cap/FIFO
	// order, the in-flight count is augmented by earlier picks in the
	// batch, the due scan itself takes FOR UPDATE SKIP LOCKED on the emails rows,
	// so concurrent claimers never take the same row (a concurrent
	// claimer skips rows this transaction has locked and retries on its
	// next loop iteration after this batch commits). The sender-domain/effective-type resolution mirrors
	// the worker handoff precedence (see the single-claim comment).
	// Bounded fast path: the recursive materialized claim below locks the
	// ENTIRE due set before applying the limit, which costs O(due set) per
	// claim (a 3,000-row backlog re-evaluated ~564,000 times across a
	// drain) solely so direct destinations get per-destination caps and
	// fairness. When neither the instance provider nor any provider row
	// is 'direct', caps and fairness cannot bind — effective type can
	// never be direct (instance fallback is $1, row types come from
	// providers) — so the claim takes the bounded ordered select instead:
	// same due predicate (queued due, scheduled due, stale-sending lease
	// reclaim), same broadcast-then-FIFO order, LIMIT applied before the
	// lock so only the claimed rows are ever locked or returned, raw_mime
	// riding along. Whenever providerName is 'direct' the materialized
	// path below runs unchanged. The id tiebreaker only orders rows the
	// original order left tied (identical broadcast class,
	// next_attempt_at, created_at).
	//
	// The fast path is gated inside its own SQL statement
	// (AND NOT EXISTS direct provider), so the decision and the picks
	// share one statement snapshot: a direct provider committed
	// before that statement executes makes it return zero rows, and
	// the claim then falls back to the materialized direct-aware
	// query in this same transaction instead of delaying direct
	// sends to a later claim. A direct provider committed after the
	// fast statement but before handoff is caught by the worker
	// (FastPathClaim requeue in send_outcomes.go / worker.go): the
	// stamped flag travels on every returned Email.
	fastPath := providerName != "direct"
	destDomain := "lower(regexp_replace(split_part(r.address, '@', 2), '[^a-zA-Z0-9.-].*$', ''))"
	materializedQuery := fmt.Sprintf(`
		WITH RECURSIVE
		sending_dest AS MATERIALIZED (
			SELECT e2.id AS email_id, %s AS dest_domain
			FROM emails e2
			JOIN email_recipients r ON r.email_id = e2.id
			LEFT JOIN domains d2 ON d2.project_id = e2.project_id
				AND lower(d2.name) = lower(split_part(regexp_replace(e2.sender, '^.*@', ''), '>', 1))
			LEFT JOIN projects pr2 ON pr2.id = e2.project_id
			LEFT JOIN providers p2 ON p2.id = coalesce(d2.provider_id, pr2.default_provider_id)
			WHERE e2.status = 'sending' AND e2.updated_at >= now() - interval '2 minutes'
			  AND CASE WHEN coalesce(cardinality(d2.provider_chain), 0) > 0
			           THEN EXISTS (SELECT 1 FROM providers pc2 WHERE pc2.id = ANY(d2.provider_chain) AND pc2.type = 'direct')
			           ELSE coalesce(p2.type, $1) = 'direct'
			      END
		),
		due AS MATERIALIZED (
			SELECT e.id, e.status AS prior_status, e.project_id, e.message_id,
				coalesce(pv.id, '') AS provider_id, coalesce(pv.type, '') AS provider_type,
				(e.tags ? 'broadcast') AS broadcast,
				CASE WHEN coalesce(cardinality(d.provider_chain), 0) > 0
				     THEN CASE WHEN EXISTS (SELECT 1 FROM providers pc WHERE pc.id = ANY(d.provider_chain) AND pc.type = 'direct') THEN 'direct' ELSE '' END
				     ELSE coalesce(pv.type, $1)
				END AS eff_type,
				e.next_attempt_at, e.created_at,
				coalesce((SELECT array_agg(DISTINCT lower(regexp_replace(split_part(r.address, '@', 2), '[^a-zA-Z0-9.-].*$', '')))
					FROM email_recipients r WHERE r.email_id = e.id), ARRAY[]::text[]) AS dest_domains,
				coalesce((SELECT count(DISTINCT sd.email_id) FROM sending_dest sd
					WHERE sd.dest_domain = ANY (SELECT lower(regexp_replace(split_part(r.address, '@', 2), '[^a-zA-Z0-9.-].*$', '')) FROM email_recipients r WHERE r.email_id = e.id)
					  AND sd.email_id <> e.id), 0) AS base_inflight
			FROM (SELECT * FROM emails e0 WHERE e0.mode = 'live' AND e0.status IN ('queued', 'scheduled', 'sending')
			  AND ((e0.status = 'queued' AND e0.next_attempt_at <= now())
			   OR (e0.status = 'scheduled' AND e0.scheduled_at <= now())
			   OR (e0.status = 'sending' AND e0.updated_at < now() - interval '2 minutes'))
			  FOR UPDATE SKIP LOCKED) e
			LEFT JOIN domains d ON d.project_id = e.project_id
				AND lower(d.name) = lower(split_part(regexp_replace(e.sender, '^.*@', ''), '>', 1))
			LEFT JOIN projects pr ON pr.id = e.project_id
			LEFT JOIN providers pv ON pv.id = coalesce(d.provider_id, pr.default_provider_id)
			WHERE e.mode = 'live' AND e.status IN ('queued', 'scheduled', 'sending')
			  AND ((e.status = 'queued' AND e.next_attempt_at <= now())
			   OR (e.status = 'scheduled' AND e.scheduled_at <= now())
			   OR (e.status = 'sending' AND e.updated_at < now() - interval '2 minutes'))
		),
		picks(id, prior_status, project_id, message_id, provider_id, provider_type, rn, picked) AS (
			SELECT id, prior_status, project_id, message_id, provider_id, provider_type, 1, ARRAY[id]
			FROM (
				SELECT due.id, due.prior_status, due.project_id, due.message_id, due.provider_id, due.provider_type
				FROM due
				WHERE due.eff_type <> 'direct' OR due.base_inflight < $2
				ORDER BY due.broadcast, CASE WHEN due.eff_type = 'direct' THEN due.base_inflight ELSE 0 END, due.next_attempt_at, due.created_at
				LIMIT 1
			) a
			UNION ALL
			SELECT s.id, s.prior_status, s.project_id, s.message_id, s.provider_id, s.provider_type, pk.rn + 1, pk.picked || s.id
			FROM picks pk,
			LATERAL (
				SELECT due.id, due.prior_status, due.project_id, due.message_id, due.provider_id, due.provider_type
				FROM due
				WHERE NOT (due.id = ANY(pk.picked))
				  AND (due.eff_type <> 'direct' OR due.base_inflight + (SELECT count(DISTINCT pd.id) FROM due pd WHERE pd.id = ANY(pk.picked) AND pd.eff_type = 'direct' AND pd.dest_domains && due.dest_domains) < $2)
				ORDER BY due.broadcast, CASE WHEN due.eff_type = 'direct' THEN due.base_inflight + (SELECT count(DISTINCT pd.id) FROM due pd WHERE pd.id = ANY(pk.picked) AND pd.eff_type = 'direct' AND pd.dest_domains && due.dest_domains) ELSE 0 END, due.next_attempt_at, due.created_at
				LIMIT 1
			) s
			WHERE pk.rn < $3
		)
		SELECT id, prior_status, project_id, message_id, provider_id, provider_type FROM picks ORDER BY rn`, destDomain)
	var claimQuery string
	claimArgs := []any{providerName, DirectPerDestinationConcurrency, limit}
	if fastPath {
		claimQuery = `
		SELECT e.id, e.status AS prior_status, e.project_id, e.message_id,
			coalesce(pv.id, '') AS provider_id, coalesce(pv.type, '') AS provider_type, e.raw_mime
		FROM (
			SELECT * FROM emails e0
			WHERE e0.mode = 'live'
			  AND NOT EXISTS (SELECT 1 FROM providers WHERE type = 'direct')
			  AND ((e0.status = 'queued' AND e0.next_attempt_at <= now())
			   OR (e0.status = 'scheduled' AND e0.scheduled_at <= now())
			   OR (e0.status = 'sending' AND e0.updated_at < now() - interval '2 minutes'))
			ORDER BY (e0.tags ? 'broadcast'), e0.next_attempt_at, e0.created_at, e0.id
			LIMIT $1
			FOR UPDATE SKIP LOCKED
		) e
		LEFT JOIN domains d ON d.project_id = e.project_id
			AND lower(d.name) = lower(split_part(regexp_replace(e.sender, '^.*@', ''), '>', 1))
		LEFT JOIN projects pr ON pr.id = e.project_id
		LEFT JOIN providers pv ON pv.id = coalesce(d.provider_id, pr.default_provider_id)
		WHERE e.mode = 'live' AND e.status IN ('queued', 'scheduled', 'sending')
		  AND ((e.status = 'queued' AND e.next_attempt_at <= now())
		   OR (e.status = 'scheduled' AND e.scheduled_at <= now())
		   OR (e.status = 'sending' AND e.updated_at < now() - interval '2 minutes'))
		ORDER BY (e.tags ? 'broadcast'), e.next_attempt_at, e.created_at, e.id`
		claimArgs = []any{limit}
	} else {
		claimQuery = materializedQuery
	}
	runClaim := func(query string, isFast bool, args ...any) ([]pickedRow, error) {
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return nil, fmt.Errorf("claim emails: %w", err)
		}
		var got []pickedRow
		for rows.Next() {
			var p pickedRow
			var scanErr error
			if isFast {
				scanErr = rows.Scan(&p.id, &p.priorStatus, &p.projectID, &p.messageID, &p.providerID, &p.providerType, &p.rawMIME)
				p.hasRaw = true
			} else {
				scanErr = rows.Scan(&p.id, &p.priorStatus, &p.projectID, &p.messageID, &p.providerID, &p.providerType)
			}
			if scanErr != nil {
				rows.Close()
				return nil, fmt.Errorf("scan claim pick: %w", scanErr)
			}
			got = append(got, p)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, fmt.Errorf("claim emails: %w", err)
		}
		rows.Close()
		return got, nil
	}
	picks, err := runClaim(claimQuery, fastPath, claimArgs...)
	if err != nil {
		return nil, err
	}
	// Gated fast path returned nothing: a direct provider committed
	// before its statement snapshot explains the zero rows (the gate
	// filtered every due row). Run the materialized direct-aware
	// query now, in this same transaction, so direct sends are not
	// delayed to a later claim. With no direct provider this was a
	// genuinely empty due set and there is nothing to fall back to.
	if fastPath && len(picks) == 0 {
		var anyDirect bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM providers WHERE type = 'direct')`).Scan(&anyDirect); err != nil {
			return nil, fmt.Errorf("check direct providers: %w", err)
		}
		if anyDirect {
			matPicks, err := runClaim(materializedQuery, false, providerName, DirectPerDestinationConcurrency, limit)
			if err != nil {
				return nil, err
			}
			picks = matPicks
			fastPath = false
		}
	}
	if len(picks) == 0 {
		return nil, nil
	}
	for _, p := range picks {
		if p.priorStatus == "scheduled" {
			if _, err := insertEventTx(ctx, tx, p.projectID, "email.queued", "email", p.id, map[string]any{
				"detail":     "The scheduled time arrived and the email entered the outbox",
				"message_id": p.messageID,
			}); err != nil {
				return nil, err
			}
		}
	}
	ids := make([]string, len(picks))
	for i, p := range picks {
		ids[i] = p.id
	}
	attemptsByID := make(map[string]int, len(picks))
	updateRows, err := tx.Query(ctx, `
		UPDATE emails SET status = 'sending', attempts = attempts + 1, updated_at = now()
		WHERE id = ANY($1) RETURNING id, attempts`, ids)
	if err != nil {
		return nil, fmt.Errorf("mark sending: %w", err)
	}
	for updateRows.Next() {
		var id string
		var attempt int
		if err := updateRows.Scan(&id, &attempt); err != nil {
			updateRows.Close()
			return nil, fmt.Errorf("scan sending update: %w", err)
		}
		attemptsByID[id] = attempt
	}
	if err := updateRows.Err(); err != nil {
		updateRows.Close()
		return nil, fmt.Errorf("mark sending: %w", err)
	}
	updateRows.Close()
	if len(attemptsByID) != len(picks) {
		return nil, fmt.Errorf("mark sending: updated %d of %d claimed emails", len(attemptsByID), len(picks))
	}
	eventIDs := make([]string, 0, len(picks))
	eventAts := make([]time.Time, 0, len(picks))
	for _, p := range picks {
		attempt := attemptsByID[p.id]
		attemptData := map[string]any{
			"detail":     fmt.Sprintf("Provider handoff attempt %d claimed", attempt),
			"attempt":    attempt,
			"provider":   providerName,
			"message_id": p.messageID,
		}
		if p.providerType != "" {
			attemptData["provider"] = p.providerType
			attemptData["provider_id"] = p.providerID
		}
		ev, err := insertEventTx(ctx, tx, p.projectID, "email.attempted", "email", p.id, attemptData)
		if err != nil {
			return nil, err
		}
		eventIDs = append(eventIDs, p.id)
		eventAts = append(eventAts, ev.CreatedAt)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE emails e SET last_event_at = v.ts
		FROM unnest($1::text[], $2::timestamptz[]) AS v(id, ts)
		WHERE e.id = v.id`, eventIDs, eventAts); err != nil {
		return nil, fmt.Errorf("set last_event_at: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit claim: %w", err)
	}
	// Read the batch back in pick order: one query for the rows, one
	// for recipients, one for attachments, one for raw MIME, instead
	// of all four per email as the single claim read them.
	out := make([]Email, len(picks))
	indexByID := make(map[string]int, len(picks))
	for i, p := range picks {
		indexByID[p.id] = i
	}
	emailRows, err := s.db.Query(ctx, `SELECT `+emailColumns+` FROM emails WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("read claimed emails: %w", err)
	}
	for emailRows.Next() {
		e, err := s.scanEmail(emailRows)
		if err != nil {
			emailRows.Close()
			return nil, fmt.Errorf("read claimed emails: %w", err)
		}
		i, ok := indexByID[e.ID]
		if !ok {
			emailRows.Close()
			return nil, fmt.Errorf("read claimed emails: unexpected email %s", e.ID)
		}
		out[i] = e
	}
	if err := emailRows.Err(); err != nil {
		emailRows.Close()
		return nil, fmt.Errorf("read claimed emails: %w", err)
	}
	emailRows.Close()
	recipientRows, err := s.db.Query(ctx, `
		SELECT email_id, kind, address, status FROM email_recipients
		WHERE email_id = ANY($1)
		ORDER BY email_id, CASE kind WHEN 'to' THEN 0 WHEN 'cc' THEN 1 ELSE 2 END, address`, ids)
	if err != nil {
		return nil, fmt.Errorf("email recipients: %w", err)
	}
	for recipientRows.Next() {
		var emailID string
		var r Recipient
		if err := recipientRows.Scan(&emailID, &r.Kind, &r.Address, &r.Status); err != nil {
			recipientRows.Close()
			return nil, fmt.Errorf("scan recipient: %w", err)
		}
		out[indexByID[emailID]].Recipients = append(out[indexByID[emailID]].Recipients, r)
	}
	if err := recipientRows.Err(); err != nil {
		recipientRows.Close()
		return nil, err
	}
	recipientRows.Close()
	attachmentRows, err := s.db.Query(ctx, `
		SELECT email_id, filename, content_type, size_bytes, content, content_key
		FROM email_attachments WHERE email_id = ANY($1) ORDER BY email_id, position`, ids)
	if err != nil {
		return nil, fmt.Errorf("email attachments: %w", err)
	}
	type attachmentRef struct {
		emailIndex      int
		attachmentIndex int
		key             *string
	}
	var refs []attachmentRef
	for attachmentRows.Next() {
		var emailID string
		var a Attachment
		var key *string
		if err := attachmentRows.Scan(&emailID, &a.Filename, &a.ContentType, &a.SizeBytes, &a.Content, &key); err != nil {
			attachmentRows.Close()
			return nil, fmt.Errorf("scan attachment: %w", err)
		}
		i := indexByID[emailID]
		refs = append(refs, attachmentRef{emailIndex: i, attachmentIndex: len(out[i].Attachments), key: key})
		out[i].Attachments = append(out[i].Attachments, a)
	}
	if err := attachmentRows.Err(); err != nil {
		attachmentRows.Close()
		return nil, err
	}
	attachmentRows.Close()
	for _, ref := range refs {
		if ref.key == nil {
			continue
		}
		if s.blobs == nil {
			return nil, ErrBlobUnavailable
		}
		data, err := s.blobs.Get(ctx, *ref.key)
		if err != nil {
			return nil, fmt.Errorf("read attachment object: %w", err)
		}
		a := &out[ref.emailIndex].Attachments[ref.attachmentIndex]
		if int64(len(data)) != a.SizeBytes {
			return nil, fmt.Errorf("read attachment object: size mismatch for %s", *ref.key)
		}
		a.Content = data
	}
	// The bounded claim selects raw_mime with the picked rows, so the
	// fast path skips this round trip entirely; the recursive path does
	// not carry raw_mime through its picks and reads it back in one
	// batched query, as before.
	allHaveRaw := true
	for _, p := range picks {
		if !p.hasRaw {
			allHaveRaw = false
			break
		}
	}
	if allHaveRaw {
		for _, p := range picks {
			idx := indexByID[p.id]
			raw, err := s.openBodyBytes(out[idx].ProjectID, "email_raw_mime", p.rawMIME)
			if err != nil {
				return nil, fmt.Errorf("read claimed raw mime: %w", err)
			}
			out[idx].RawMIME = raw
		}
	} else {
		rawRows, err := s.db.Query(ctx, `SELECT id, raw_mime FROM emails WHERE id = ANY($1)`, ids)
		if err != nil {
			return nil, fmt.Errorf("read claimed raw mime: %w", err)
		}
		for rawRows.Next() {
			var emailID string
			var raw []byte
			if err := rawRows.Scan(&emailID, &raw); err != nil {
				rawRows.Close()
				return nil, fmt.Errorf("read claimed raw mime: %w", err)
			}
			idx := indexByID[emailID]
			plain, err := s.openBodyBytes(out[idx].ProjectID, "email_raw_mime", raw)
			if err != nil {
				rawRows.Close()
				return nil, fmt.Errorf("read claimed raw mime: %w", err)
			}
			out[idx].RawMIME = plain
		}
		if err := rawRows.Err(); err != nil {
			rawRows.Close()
			return nil, fmt.Errorf("read claimed raw mime: %w", err)
		}
		rawRows.Close()
	}
	for i := range out {
		out[i].FastPathClaim = fastPath
	}
	return out, nil
}

func transitionEmail(ctx context.Context, s *Store, emailID, status, detail, response string, provider, providerMessageID *string, nextAttempt *time.Time) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var projectID, messageID string
	var tagsRaw []byte
	if nextAttempt != nil {
		err = tx.QueryRow(ctx, `
			UPDATE emails SET status = $2, last_error = $3, next_attempt_at = $4, updated_at = now()
			WHERE id = $1 RETURNING project_id, tags, message_id`, emailID, status, response, *nextAttempt,
		).Scan(&projectID, &tagsRaw, &messageID)
	} else if status == "sent" {
		err = tx.QueryRow(ctx, `
			UPDATE emails SET status = $2, provider = $3, provider_message_id = $4, sent_at = now(), updated_at = now(), last_error = NULL
			WHERE id = $1 RETURNING project_id, tags, message_id`, emailID, status, provider, providerMessageID,
		).Scan(&projectID, &tagsRaw, &messageID)
	} else {
		err = tx.QueryRow(ctx, `
			UPDATE emails SET status = $2, last_error = $3, updated_at = now()
			WHERE id = $1 RETURNING project_id, tags, message_id`, emailID, status, response,
		).Scan(&projectID, &tagsRaw, &messageID)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("transition email: %w", err)
	}
	typ := "email." + status
	evData := map[string]any{
		"detail": detail, "response": response, "provider": provider, "message_id": messageID,
	}
	var tags map[string]string
	if len(tagsRaw) > 0 {
		_ = json.Unmarshal(tagsRaw, &tags)
	}
	if len(tags) > 0 {
		evData["tags"] = tags
	}
	ev, err := insertEventTx(ctx, tx, projectID, typ, "email", emailID, evData)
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
	var projectID, messageID string
	var tagsRaw []byte
	if err := tx.QueryRow(ctx, `SELECT project_id, tags, message_id FROM emails WHERE id = $1 FOR UPDATE`, emailID).Scan(&projectID, &tagsRaw, &messageID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	var tags map[string]string
	if len(tagsRaw) > 0 {
		_ = json.Unmarshal(tagsRaw, &tags)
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
		dropData := map[string]any{
			"detail":     address + " is on the suppression list and was dropped before provider handoff",
			"recipient":  address,
			"reason":     sup.Reason,
			"message_id": messageID,
		}
		if len(tags) > 0 {
			dropData["tags"] = tags
		}
		ev, err := insertEventTx(ctx, tx, projectID, "email.suppressed", "email", emailID, dropData)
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
