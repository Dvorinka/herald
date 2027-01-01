package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
	"github.com/Dvorinka/herald/internal/messageid"
)

// errFastPathFanout signals that the project has a webhook endpoint matching
// this event, so the caller rolls this transaction back and re-runs the
// general event path (which writes the fan-out deliveries atomically).
var errFastPathFanout = errors.New("fast email path encountered a matching webhook endpoint")

// fastEmailEligible reports whether this input has the plain-accept shape the
// pipelined path implements. Everything else keeps the general transaction.
func fastEmailEligible(in CreateEmailInput) bool {
	return in.IdempotencyKey == "" && in.SimulatedOutcome == "" &&
		len(in.Dropped) == 0 && len(in.Attachments) == 0
}

// createEmailFastTx writes the plain accept shape in one pipelined round trip:
// the email row, its recipients, the first event and the active-endpoint probe
// all leave together and execute in order in tx. If an endpoint matches, it
// returns errFastPathFanout after the batch; the caller rolls back and retries
// through createEmailTx so webhook fan-out stays exactly as specified.
func (s *Store) createEmailFastTx(ctx context.Context, tx pgx.Tx, in CreateEmailInput) (Email, bool, error) {
	mode := in.Mode
	if mode != "test" {
		mode = "live"
	}
	status := "queued"
	if mode == "test" {
		status = "test"
	}
	if status == "queued" && in.ScheduledAt != nil && in.ScheduledAt.After(time.Now()) {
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
		ID: emailID, MessageID: messageID, ProjectID: in.ProjectID,
		Status: status, Mode: mode, Sender: in.Sender, Subject: in.Subject,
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

	eventType := "email.queued"
	detail := "Accepted by the API"
	if status == "scheduled" {
		eventType = "email.scheduled"
		detail = "Scheduled by the API"
	}
	if status == "test" {
		eventType = "email.test"
		detail = "Accepted with a test-mode key; recorded in the sandbox and never handed to a provider"
	}
	if status == "suppressed" {
		eventType = "email.suppressed"
		detail = "Every recipient is on the suppression list; the provider was never called"
	}
	firstData := map[string]any{"detail": detail, "message_id": e.MessageID}
	if len(e.Tags) > 0 {
		firstData["tags"] = e.Tags
	}
	eventData, err := json.Marshal(firstData)
	if err != nil {
		return Email{}, false, fmt.Errorf("event data: %w", err)
	}
	eventID := id.New("ev")
	kinds, addresses := recipientGroups(in.To, in.CC, in.BCC)

	storedHTML, storedText, storedRawMIME, err := s.sealEmailBodies(ctx, e.ProjectID, e.HTML, e.Text, e.RawMIME)
	if err != nil {
		return Email{}, false, err
	}
	batch := &pgx.Batch{}
	batch.Queue(`
		INSERT INTO emails (id, message_id, project_id, status, sender, subject, html, text, reply_to, headers, tags, scheduled_at, template_id, template_version, variables, api_key_id, mode, topic_id, raw_mime, last_event_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, now())
		RETURNING created_at, updated_at, next_attempt_at`,
		e.ID, e.MessageID, e.ProjectID, e.Status, e.Sender, e.Subject, storedHTML, storedText, e.ReplyTo,
		headersRaw, tagsRaw, e.ScheduledAt, e.TemplateID, e.TemplateVersion, varsRaw, e.APIKeyID,
		e.Mode, e.TopicID, storedRawMIME)
	if len(addresses) > 0 {
		batch.Queue(`
			INSERT INTO email_recipients (email_id, kind, address)
			SELECT $1, t.kind, t.address FROM unnest($2::text[], $3::text[]) AS t(kind, address)`,
			e.ID, kinds, addresses)
	}
	batch.Queue(`
		INSERT INTO events (id, project_id, type, subject_type, subject_id, data, actor_api_key_id, actor_user_id, actor_ip)
		VALUES ($1, $2, $3, 'email', $4, $5, NULLIF($6, ''), NULLIF($7, ''), NULLIF($8, ''))
		RETURNING created_at`,
		eventID, e.ProjectID, eventType, e.ID, string(eventData),
		in.APIKeyID, in.ActorUserID, "")
	batch.Queue(`
		SELECT id, events FROM webhook_endpoints
		WHERE project_id = $1 AND status <> 'disabled'`, e.ProjectID)

	br := tx.SendBatch(ctx, batch)
	if err := br.QueryRow().Scan(&e.CreatedAt, &e.UpdatedAt, &e.NextAttemptAt); err != nil {
		_ = br.Close()
		if isUniqueConstraint(err, "emails_project_message_id") {
			return Email{}, false, ErrMessageIDExists
		}
		return Email{}, false, fmt.Errorf("insert email: %w", err)
	}
	if len(addresses) > 0 {
		if _, err := br.Exec(); err != nil {
			_ = br.Close()
			return Email{}, false, fmt.Errorf("insert recipient: %w", err)
		}
	}
	var eventCreatedAt time.Time
	if err := br.QueryRow().Scan(&eventCreatedAt); err != nil {
		_ = br.Close()
		return Email{}, false, fmt.Errorf("insert event: %w", err)
	}
	rows, err := br.Query()
	if err != nil {
		_ = br.Close()
		return Email{}, false, fmt.Errorf("event webhooks: %w", err)
	}
	matched := false
	for rows.Next() {
		var endpointID string
		var filters []string
		if err := rows.Scan(&endpointID, &filters); err != nil {
			rows.Close()
			_ = br.Close()
			return Email{}, false, fmt.Errorf("scan webhook endpoint: %w", err)
		}
		if eventMatches(filters, eventType) {
			matched = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		_ = br.Close()
		return Email{}, false, err
	}
	rows.Close()
	if err := br.Close(); err != nil {
		return Email{}, false, fmt.Errorf("fast email batch: %w", err)
	}
	if matched {
		return Email{}, false, errFastPathFanout
	}

	for i, address := range addresses {
		e.Recipients = append(e.Recipients, Recipient{Kind: kinds[i], Address: address, Status: "queued"})
	}
	e.LastEventAt = &eventCreatedAt
	return e, false, nil
}
