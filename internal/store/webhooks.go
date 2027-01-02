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

// WebhookDisableAfter is the continuous-failure window promised by ROADMAP
// §4.6 before an endpoint is switched off.
const WebhookDisableAfter = 5 * 24 * time.Hour

// WebhookSecretRotationGrace is how long a replaced signing secret remains
// valid as a second signature, per ROADMAP §4.6.
const WebhookSecretRotationGrace = 24 * time.Hour

type RotatedWebhookSecret struct {
	SecretEncrypted []byte
	ExpiresAt       time.Time
}

type WebhookEndpoint struct {
	ID                      string
	ProjectID               string
	URL                     string
	Description             string
	Events                  []string
	InboundInclude          []string
	PayloadFormat           string
	CustomHeadersEncrypted  []byte
	SecretEncrypted         []byte
	PreviousSecrets         []RotatedWebhookSecret
	PreviousSecretExpiresAt *time.Time
	Status                  string
	FailingSince            *time.Time
	CreatedAt               time.Time
	Waiting                 int
}

type DeliveryAttempt struct {
	N          int       `json:"n"`
	At         time.Time `json:"at"`
	StatusCode *int      `json:"status_code"`
	DurationMS int64     `json:"duration_ms"`
	Error      *string   `json:"error"`
}

type WebhookDelivery struct {
	ID            string
	ProjectID     string
	EndpointID    string
	EventID       string
	EventType     string
	Status        string
	RequestBody   string
	ResponseBody  *string
	Attempts      []DeliveryAttempt
	MaxAttempts   int
	NextAttemptAt *time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// WebhookEndpointOptions holds optional connector fields on endpoint creation.
type WebhookEndpointOptions struct {
	PayloadFormat          string
	CustomHeadersEncrypted []byte
}

// UpdateWebhookEndpointOptions holds optional connector updates. When
// SetCustomHeaders is true and CustomHeadersEncrypted is empty, stored headers
// are cleared to NULL.
type UpdateWebhookEndpointOptions struct {
	PayloadFormat          *string
	SetCustomHeaders       bool
	CustomHeadersEncrypted []byte
}

func scanEndpoint(row pgx.Row) (WebhookEndpoint, error) {
	var ep WebhookEndpoint
	err := row.Scan(&ep.ID, &ep.ProjectID, &ep.URL, &ep.Description, &ep.Events, &ep.InboundInclude, &ep.PayloadFormat, &ep.CustomHeadersEncrypted, &ep.SecretEncrypted,
		&ep.PreviousSecretExpiresAt, &ep.Status, &ep.FailingSince, &ep.CreatedAt)
	if err == nil {
		if ep.InboundInclude == nil {
			ep.InboundInclude = []string{}
		}
		if ep.PayloadFormat == "" {
			ep.PayloadFormat = "herald"
		}
	}
	return ep, err
}

const endpointColumns = `id, project_id, url, description, events, inbound_include, payload_format, custom_headers_encrypted, secret_encrypted, previous_secret_expires_at, status, failing_since, created_at`

func (s *Store) CreateWebhookEndpoint(ctx context.Context, projectID, url, description string, events, inboundInclude []string, secretEncrypted []byte, actors ...EventActor) (WebhookEndpoint, error) {
	return s.CreateWebhookEndpointWithOptions(ctx, projectID, url, description, events, inboundInclude, secretEncrypted, WebhookEndpointOptions{}, actors...)
}

func (s *Store) CreateWebhookEndpointWithOptions(ctx context.Context, projectID, url, description string, events, inboundInclude []string, secretEncrypted []byte, opts WebhookEndpointOptions, actors ...EventActor) (WebhookEndpoint, error) {
	if inboundInclude == nil {
		inboundInclude = []string{}
	}
	payloadFormat := opts.PayloadFormat
	if payloadFormat == "" {
		payloadFormat = "herald"
	}
	var customHeaders []byte
	if len(opts.CustomHeadersEncrypted) > 0 {
		customHeaders = opts.CustomHeadersEncrypted
	}
	ep := WebhookEndpoint{
		ID: id.New("we"), ProjectID: projectID, URL: url, Description: description, Events: events,
		InboundInclude: inboundInclude, PayloadFormat: payloadFormat, CustomHeadersEncrypted: customHeaders,
		SecretEncrypted: secretEncrypted, Status: "enabled",
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return WebhookEndpoint{}, fmt.Errorf("begin create webhook endpoint: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	err = tx.QueryRow(ctx, `
		INSERT INTO webhook_endpoints (id, project_id, url, description, events, inbound_include, payload_format, custom_headers_encrypted, secret_encrypted)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING created_at`, ep.ID, projectID, url, description, events, inboundInclude, payloadFormat, customHeaders, secretEncrypted,
	).Scan(&ep.CreatedAt)
	if err != nil {
		return WebhookEndpoint{}, fmt.Errorf("create webhook endpoint: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "webhook_endpoint.created", "webhook_endpoint", ep.ID, map[string]any{
		"url": ep.URL, "events": ep.Events,
	}, firstActor(actors)); err != nil {
		return WebhookEndpoint{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return WebhookEndpoint{}, fmt.Errorf("commit create webhook endpoint: %w", err)
	}
	return ep, nil
}

// UpdateWebhookEndpoint changes only mutable endpoint fields. Nil arguments
// leave their column unchanged; a non-nil inboundInclude pointing at an
// empty slice clears the selection.
func (s *Store) UpdateWebhookEndpoint(ctx context.Context, projectID, endpointID string, url, description *string, events []string, inboundInclude *[]string, actor EventActor) (WebhookEndpoint, error) {
	return s.UpdateWebhookEndpointWithOptions(ctx, projectID, endpointID, url, description, events, inboundInclude, UpdateWebhookEndpointOptions{}, actor)
}

func (s *Store) UpdateWebhookEndpointWithOptions(ctx context.Context, projectID, endpointID string, url, description *string, events []string, inboundInclude *[]string, opts UpdateWebhookEndpointOptions, actor EventActor) (WebhookEndpoint, error) {
	if events != nil && len(events) == 0 {
		return WebhookEndpoint{}, errors.New("webhook endpoint events must not be empty")
	}
	var includeArg []string
	if inboundInclude != nil {
		includeArg = *inboundInclude
	}
	var customHeaders []byte
	if opts.SetCustomHeaders && len(opts.CustomHeadersEncrypted) > 0 {
		customHeaders = opts.CustomHeadersEncrypted
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return WebhookEndpoint{}, fmt.Errorf("begin update webhook endpoint: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ep, err := scanEndpoint(tx.QueryRow(ctx, `
		UPDATE webhook_endpoints
		SET url = COALESCE($3::text, url),
		    description = COALESCE($4::text, description),
		    events = COALESCE($5::text[], events),
		    inbound_include = COALESCE($6::text[], inbound_include),
		    payload_format = COALESCE($7::text, payload_format),
		    custom_headers_encrypted = CASE WHEN $8::boolean THEN $9::bytea ELSE custom_headers_encrypted END
		WHERE project_id = $1 AND id = $2
		RETURNING `+endpointColumns, projectID, endpointID, url, description, events, includeArg, opts.PayloadFormat, opts.SetCustomHeaders, customHeaders))
	if errors.Is(err, pgx.ErrNoRows) {
		return WebhookEndpoint{}, ErrNotFound
	}
	if err != nil {
		return WebhookEndpoint{}, fmt.Errorf("update webhook endpoint: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "webhook_endpoint.updated", "webhook_endpoint", ep.ID, map[string]any{
		"url": ep.URL, "events": ep.Events,
	}, actor); err != nil {
		return WebhookEndpoint{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return WebhookEndpoint{}, fmt.Errorf("commit update webhook endpoint: %w", err)
	}
	return ep, nil
}

// RotateWebhookEndpointSecret installs newSecretEncrypted and keeps every
// replaced secret valid until its own expiry, so back-to-back rotations do not
// shorten a grace window already returned to a caller.
func (s *Store) RotateWebhookEndpointSecret(ctx context.Context, projectID, endpointID string, newSecretEncrypted []byte, expiresAt time.Time, actor EventActor) (WebhookEndpoint, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return WebhookEndpoint{}, err
	}
	defer tx.Rollback(ctx)
	var replacedSecret []byte
	err = tx.QueryRow(ctx, `
		SELECT secret_encrypted FROM webhook_endpoints
		WHERE project_id = $1 AND id = $2
		FOR UPDATE`, projectID, endpointID).Scan(&replacedSecret)
	if errors.Is(err, pgx.ErrNoRows) {
		return WebhookEndpoint{}, ErrNotFound
	}
	if err != nil {
		return WebhookEndpoint{}, fmt.Errorf("lock webhook endpoint secret: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO webhook_endpoint_previous_secrets (endpoint_id, secret_encrypted, expires_at)
		VALUES ($1, $2, $3)`, endpointID, replacedSecret, expiresAt); err != nil {
		return WebhookEndpoint{}, fmt.Errorf("retain replaced webhook secret: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE webhook_endpoints
		SET secret_encrypted = $3,
		    previous_secret_expires_at = (
		        SELECT max(expires_at) FROM webhook_endpoint_previous_secrets
		        WHERE endpoint_id = $2 AND expires_at > now()
		    )
		WHERE project_id = $1 AND id = $2`, projectID, endpointID, newSecretEncrypted); err != nil {
		return WebhookEndpoint{}, fmt.Errorf("install webhook endpoint secret: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM webhook_endpoint_previous_secrets
		WHERE endpoint_id = $1 AND expires_at <= now()`, endpointID); err != nil {
		return WebhookEndpoint{}, fmt.Errorf("prune expired webhook secrets: %w", err)
	}
	ep, err := scanEndpoint(tx.QueryRow(ctx, `SELECT `+endpointColumns+` FROM webhook_endpoints WHERE project_id = $1 AND id = $2`, projectID, endpointID))
	if err != nil {
		return WebhookEndpoint{}, fmt.Errorf("read rotated webhook endpoint: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "webhook_endpoint.secret_rotated", "webhook_endpoint", ep.ID, map[string]any{
		"url": ep.URL,
	}, actor); err != nil {
		return WebhookEndpoint{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return WebhookEndpoint{}, err
	}
	return ep, nil
}

func (s *Store) listEndpoints(ctx context.Context, projectID string) ([]WebhookEndpoint, error) {
	rows, err := s.db.Query(ctx, `SELECT `+endpointColumns+` FROM webhook_endpoints WHERE project_id = $1 ORDER BY created_at DESC, id DESC`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list webhook endpoints: %w", err)
	}
	defer rows.Close()
	var out []WebhookEndpoint
	for rows.Next() {
		ep, err := scanEndpoint(rows)
		if err != nil {
			return nil, fmt.Errorf("scan webhook endpoint: %w", err)
		}
		out = append(out, ep)
	}
	return out, rows.Err()
}

func (s *Store) ListWebhookEndpoints(ctx context.Context, projectID string) ([]WebhookEndpoint, error) {
	eps, err := s.listEndpoints(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for i := range eps {
		if err := s.db.QueryRow(ctx, `
			SELECT count(*) FROM webhook_deliveries
			WHERE endpoint_id = $1 AND status IN ('pending', 'retrying')`, eps[i].ID,
		).Scan(&eps[i].Waiting); err != nil {
			return nil, fmt.Errorf("count webhook deliveries: %w", err)
		}
	}
	return eps, nil
}

func (s *Store) GetWebhookEndpoint(ctx context.Context, projectID, endpointID string) (WebhookEndpoint, error) {
	ep, err := scanEndpoint(s.db.QueryRow(ctx, `SELECT `+endpointColumns+` FROM webhook_endpoints WHERE project_id = $1 AND id = $2`, projectID, endpointID))
	if errors.Is(err, pgx.ErrNoRows) {
		return WebhookEndpoint{}, ErrNotFound
	}
	if err != nil {
		return WebhookEndpoint{}, fmt.Errorf("read webhook endpoint: %w", err)
	}
	if err := s.db.QueryRow(ctx, `
		SELECT count(*) FROM webhook_deliveries
		WHERE endpoint_id = $1 AND status IN ('pending', 'retrying')`, ep.ID,
	).Scan(&ep.Waiting); err != nil {
		return WebhookEndpoint{}, fmt.Errorf("count webhook deliveries: %w", err)
	}
	return ep, nil
}

// SetWebhookEndpointStatus flips an endpoint between enabled and
// disabled (the Resend compat layer's PATCH status). Enabling also
// clears the auto-disable failure state. Anything else is rejected
// by the caller before it reaches the store.
func (s *Store) SetWebhookEndpointStatus(ctx context.Context, projectID, endpointID, status string, actor EventActor) (WebhookEndpoint, error) {
	if status != "enabled" && status != "disabled" {
		return WebhookEndpoint{}, fmt.Errorf("webhook endpoint status %q is not enabled or disabled", status)
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return WebhookEndpoint{}, fmt.Errorf("begin set webhook endpoint status: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ep, err := scanEndpoint(tx.QueryRow(ctx, `
		UPDATE webhook_endpoints
		SET status = $3,
		    failing_since = CASE WHEN $3 = 'enabled' THEN NULL ELSE failing_since END
		WHERE project_id = $1 AND id = $2
		RETURNING `+endpointColumns, projectID, endpointID, status))
	if errors.Is(err, pgx.ErrNoRows) {
		return WebhookEndpoint{}, ErrNotFound
	}
	if err != nil {
		return WebhookEndpoint{}, fmt.Errorf("update webhook endpoint status: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "webhook_endpoint.updated", "webhook_endpoint", ep.ID, map[string]any{
		"url": ep.URL, "events": ep.Events, "status": ep.Status,
	}, actor); err != nil {
		return WebhookEndpoint{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return WebhookEndpoint{}, fmt.Errorf("commit webhook endpoint status: %w", err)
	}
	return ep, nil
}

func (s *Store) DeleteWebhookEndpoint(ctx context.Context, projectID, endpointID string, actor EventActor) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete webhook endpoint: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var url string
	err = tx.QueryRow(ctx, `DELETE FROM webhook_endpoints WHERE project_id = $1 AND id = $2 RETURNING url`, projectID, endpointID).Scan(&url)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("delete webhook endpoint: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "webhook_endpoint.deleted", "webhook_endpoint", endpointID, map[string]any{
		"url": url,
	}, actor); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit delete webhook endpoint: %w", err)
	}
	return nil
}

func scanDelivery(row pgx.Row) (WebhookDelivery, error) {
	var d WebhookDelivery
	var attemptsRaw []byte
	err := row.Scan(&d.ID, &d.ProjectID, &d.EndpointID, &d.EventID, &d.EventType, &d.Status,
		&d.RequestBody, &d.ResponseBody, &attemptsRaw, &d.MaxAttempts, &d.NextAttemptAt, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		return WebhookDelivery{}, err
	}
	d.Attempts = []DeliveryAttempt{}
	if len(attemptsRaw) > 0 {
		if err := json.Unmarshal(attemptsRaw, &d.Attempts); err != nil {
			return WebhookDelivery{}, fmt.Errorf("delivery attempts json: %w", err)
		}
	}
	return d, nil
}

const deliveryColumns = `id, project_id, endpoint_id, event_id, event_type, status, request_body, response_body,
	attempts, max_attempts, next_attempt_at, created_at, updated_at`

func (s *Store) DeliveryForEvent(ctx context.Context, projectID, endpointID, eventID string) (WebhookDelivery, error) {
	d, err := scanDelivery(s.db.QueryRow(ctx, `SELECT `+deliveryColumns+`
		FROM webhook_deliveries WHERE project_id = $1 AND endpoint_id = $2 AND event_id = $3`, projectID, endpointID, eventID))
	if errors.Is(err, pgx.ErrNoRows) {
		return WebhookDelivery{}, ErrNotFound
	}
	if err != nil {
		return WebhookDelivery{}, fmt.Errorf("read webhook delivery: %w", err)
	}
	return d, nil
}

// SetWebhookDeliveryRequestBody replaces a queued delivery's stored body.
// The dispatcher uses it to persist inbound enrichment at claim time, so the
// delivery log shows the bytes actually posted and retries resend them.
func (s *Store) SetWebhookDeliveryRequestBody(ctx context.Context, deliveryID, body string) error {
	tag, err := s.db.Exec(ctx, `UPDATE webhook_deliveries SET request_body = $2, updated_at = now() WHERE id = $1`, deliveryID, body)
	if err != nil {
		return fmt.Errorf("set webhook delivery body: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// WebhookDeliveryRequestBody reloads one delivery's current stored
// request body. The dispatcher reloads contact.* bodies right before
// posting so an erasure that redacted the queued body after claim time
// is honored instead of dispatching the stale plaintext.
func (s *Store) WebhookDeliveryRequestBody(ctx context.Context, deliveryID string) (string, error) {
	var body string
	err := s.db.QueryRow(ctx, `SELECT request_body FROM webhook_deliveries WHERE id = $1`, deliveryID).Scan(&body)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read webhook delivery body: %w", err)
	}
	return body, nil
}

func (s *Store) GetWebhookDelivery(ctx context.Context, projectID, deliveryID string) (WebhookDelivery, error) {
	d, err := scanDelivery(s.db.QueryRow(ctx, `SELECT `+deliveryColumns+`
		FROM webhook_deliveries WHERE project_id = $1 AND id = $2`, projectID, deliveryID))
	if errors.Is(err, pgx.ErrNoRows) {
		return WebhookDelivery{}, ErrNotFound
	}
	if err != nil {
		return WebhookDelivery{}, fmt.Errorf("read webhook delivery: %w", err)
	}
	return d, nil
}

func (s *Store) ListWebhookDeliveries(ctx context.Context, projectID, endpointID, cursor string, limit int) ([]WebhookDelivery, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{projectID, endpointID}
	where := "project_id = $1 AND endpoint_id = $2"
	if cursor != "" {
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM webhook_deliveries WHERE project_id = $1 AND id = $2)`, projectID, cursor).Scan(&exists); err != nil {
			return nil, "", err
		}
		if !exists {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, cursor)
		where += fmt.Sprintf(" AND id < $%d", len(args))
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(ctx, `SELECT `+deliveryColumns+` FROM webhook_deliveries WHERE `+where+`
		ORDER BY id DESC LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, "", fmt.Errorf("list webhook deliveries: %w", err)
	}
	defer rows.Close()
	var out []WebhookDelivery
	for rows.Next() {
		d, err := scanDelivery(rows)
		if err != nil {
			return nil, "", fmt.Errorf("scan webhook delivery: %w", err)
		}
		out = append(out, d)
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

// ListWebhookDeliveriesByEvent pages every delivery one event fanned out
// to, across endpoints, newest first. An event this project does not know
// is ErrNotFound, so a foreign event id is not an empty page.
func (s *Store) ListWebhookDeliveriesByEvent(ctx context.Context, projectID, eventID, cursor string, limit int) ([]WebhookDelivery, string, error) {
	var known bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM events WHERE project_id = $1 AND id = $2)`, projectID, eventID).Scan(&known); err != nil {
		return nil, "", err
	}
	if !known {
		return nil, "", ErrNotFound
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{projectID, eventID}
	where := "project_id = $1 AND event_id = $2"
	if cursor != "" {
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM webhook_deliveries WHERE project_id = $1 AND event_id = $2 AND id = $3)`, projectID, eventID, cursor).Scan(&exists); err != nil {
			return nil, "", err
		}
		if !exists {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, cursor)
		where += fmt.Sprintf(" AND id < $%d", len(args))
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(ctx, `SELECT `+deliveryColumns+` FROM webhook_deliveries WHERE `+where+`
		ORDER BY id DESC LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, "", fmt.Errorf("list webhook deliveries by event: %w", err)
	}
	defer rows.Close()
	var out []WebhookDelivery
	for rows.Next() {
		d, err := scanDelivery(rows)
		if err != nil {
			return nil, "", fmt.Errorf("scan webhook delivery: %w", err)
		}
		out = append(out, d)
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

func (s *Store) loadActivePreviousWebhookSecrets(ctx context.Context, endpointID string) ([]RotatedWebhookSecret, error) {
	rows, err := s.db.Query(ctx, `
		SELECT secret_encrypted, expires_at FROM webhook_endpoint_previous_secrets
		WHERE endpoint_id = $1 AND expires_at > now()
		ORDER BY created_at, id`, endpointID)
	if err != nil {
		return nil, fmt.Errorf("list previous webhook secrets: %w", err)
	}
	defer rows.Close()
	var out []RotatedWebhookSecret
	for rows.Next() {
		var rotated RotatedWebhookSecret
		if err := rows.Scan(&rotated.SecretEncrypted, &rotated.ExpiresAt); err != nil {
			return nil, fmt.Errorf("scan previous webhook secret: %w", err)
		}
		out = append(out, rotated)
	}
	return out, rows.Err()
}

// ClaimedWebhookDelivery is one leased delivery with its endpoint (incl.
// active rotated secrets) as read just after the lease commit, exactly as
// the single claim returned them.
type ClaimedWebhookDelivery struct {
	Delivery WebhookDelivery
	Endpoint WebhookEndpoint
}

// ClaimWebhookDelivery atomically picks one due delivery. Attempt recording is
// separate so a crash neither blocks the queue forever nor marks a remote call
// that may not have happened as successful.
func (s *Store) ClaimWebhookDelivery(ctx context.Context) (WebhookDelivery, WebhookEndpoint, bool, error) {
	batch, err := s.ClaimWebhookDeliveries(ctx, 1)
	if err != nil || len(batch) == 0 {
		return WebhookDelivery{}, WebhookEndpoint{}, false, err
	}
	return batch[0].Delivery, batch[0].Endpoint, true, nil
}

// ClaimWebhookDeliveries atomically leases up to limit due deliveries in one
// transaction (SKIP LOCKED, due order preserved), then loads the deliveries,
// their endpoints and the endpoints' active rotated secrets in one bulk
// query each — three reads for the batch instead of three per delivery, and
// one commit instead of one per delivery. The lease is the same invisible
// 30s hold on next_attempt_at as the single claim: there is no "sending"
// delivery state in the API contract, and FinishWebhookDelivery replaces
// the hold with a terminal state or the real backoff, so a crash mid-batch
// leaves every claimed row reclaimable when its hold expires. A limit
// below 1 claims nothing. Rows deleted between the lease commit and the
// bulk reads are skipped (the lease expires harmlessly).
func (s *Store) ClaimWebhookDeliveries(ctx context.Context, limit int) ([]ClaimedWebhookDelivery, error) {
	if limit < 1 {
		return nil, nil
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `
		SELECT d.id FROM webhook_deliveries d
		JOIN webhook_endpoints e ON e.id = d.endpoint_id
		WHERE d.status IN ('pending', 'retrying') AND d.next_attempt_at <= now() AND e.status <> 'disabled'
		ORDER BY d.next_attempt_at, d.created_at
		LIMIT $1
		FOR UPDATE OF d SKIP LOCKED`, limit)
	if err != nil {
		return nil, fmt.Errorf("claim webhook deliveries: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("claim webhook deliveries: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("claim webhook deliveries: %w", err)
	}
	rows.Close()
	if len(ids) == 0 {
		return nil, nil
	}
	if _, err := tx.Exec(ctx, `
		UPDATE webhook_deliveries SET next_attempt_at = now() + interval '30 seconds', updated_at = now()
		WHERE id = ANY($1)`, ids); err != nil {
		return nil, fmt.Errorf("lease webhook deliveries: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	deliveries := make(map[string]WebhookDelivery, len(ids))
	drows, err := s.db.Query(ctx, `SELECT `+deliveryColumns+` FROM webhook_deliveries WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	for drows.Next() {
		d, err := scanDelivery(drows)
		if err != nil {
			drows.Close()
			return nil, err
		}
		deliveries[d.ID] = d
	}
	if err := drows.Err(); err != nil {
		drows.Close()
		return nil, err
	}
	drows.Close()
	endpointIDs := make([]string, 0, len(ids))
	seen := make(map[string]bool)
	for _, id := range ids {
		if d, ok := deliveries[id]; ok && !seen[d.EndpointID] {
			seen[d.EndpointID] = true
			endpointIDs = append(endpointIDs, d.EndpointID)
		}
	}
	endpoints := make(map[string]WebhookEndpoint, len(endpointIDs))
	if len(endpointIDs) > 0 {
		erows, err := s.db.Query(ctx, `SELECT `+endpointColumns+` FROM webhook_endpoints WHERE id = ANY($1)`, endpointIDs)
		if err != nil {
			return nil, err
		}
		for erows.Next() {
			ep, err := scanEndpoint(erows)
			if err != nil {
				erows.Close()
				return nil, err
			}
			endpoints[ep.ID] = ep
		}
		if err := erows.Err(); err != nil {
			erows.Close()
			return nil, err
		}
		erows.Close()
		srows, err := s.db.Query(ctx, `
			SELECT endpoint_id, secret_encrypted, expires_at FROM webhook_endpoint_previous_secrets
			WHERE endpoint_id = ANY($1) AND expires_at > now()
			ORDER BY created_at, id`, endpointIDs)
		if err != nil {
			return nil, fmt.Errorf("list previous webhook secrets: %w", err)
		}
		for srows.Next() {
			var endpointID string
			var rotated RotatedWebhookSecret
			if err := srows.Scan(&endpointID, &rotated.SecretEncrypted, &rotated.ExpiresAt); err != nil {
				srows.Close()
				return nil, fmt.Errorf("scan previous webhook secret: %w", err)
			}
			if ep, ok := endpoints[endpointID]; ok {
				ep.PreviousSecrets = append(ep.PreviousSecrets, rotated)
				endpoints[endpointID] = ep
			}
		}
		if err := srows.Err(); err != nil {
			srows.Close()
			return nil, err
		}
		srows.Close()
	}
	out := make([]ClaimedWebhookDelivery, 0, len(ids))
	for _, id := range ids {
		d, ok := deliveries[id]
		if !ok {
			continue
		}
		ep, ok := endpoints[d.EndpointID]
		if !ok {
			continue
		}
		out = append(out, ClaimedWebhookDelivery{Delivery: d, Endpoint: ep})
	}
	return out, nil
}

var webhookRetrySchedule = []time.Duration{5 * time.Second, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 5 * time.Hour, 10 * time.Hour, 10 * time.Hour}

func (s *Store) FinishWebhookDelivery(ctx context.Context, deliveryID string, statusCode *int, responseBody string, deliverErr error, duration time.Duration) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	d, err := scanDelivery(tx.QueryRow(ctx, `SELECT `+deliveryColumns+` FROM webhook_deliveries WHERE id = $1 FOR UPDATE`, deliveryID))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	var errText *string
	if deliverErr != nil {
		x := deliverErr.Error()
		errText = &x
	}
	d.Attempts = append(d.Attempts, DeliveryAttempt{N: len(d.Attempts) + 1, At: time.Now().UTC(), StatusCode: statusCode, DurationMS: duration.Milliseconds(), Error: errText})
	success := deliverErr == nil && statusCode != nil && *statusCode >= 200 && *statusCode < 300
	newStatus := "retrying"
	var next *time.Time
	if success {
		newStatus = "delivered"
	} else if len(d.Attempts) >= d.MaxAttempts {
		newStatus = "failed"
	} else {
		idx := len(d.Attempts) - 1
		if idx >= len(webhookRetrySchedule) {
			idx = len(webhookRetrySchedule) - 1
		}
		t := time.Now().Add(webhookRetrySchedule[idx])
		next = &t
	}
	attemptsRaw, _ := json.Marshal(d.Attempts)
	if len(responseBody) > 4096 {
		responseBody = responseBody[:4096]
	}
	tag, err := tx.Exec(ctx, `
		UPDATE webhook_deliveries SET status = $2, attempts = $3, response_body = $4, next_attempt_at = $5, updated_at = now()
		WHERE id = $1 AND status IN ('pending', 'retrying')`, deliveryID, newStatus, string(attemptsRaw), responseBody, next)
	if err != nil {
		return fmt.Errorf("finish webhook delivery: %w", err)
	}
	if tag.RowsAffected() == 0 {
		// Already finished elsewhere: fencing means no endpoint write and
		// no duplicate failure bookkeeping for this delivery.
		return tx.Commit(ctx)
	}
	if success {
		// Only endpoints that actually need recovery are rewritten, so a
		// healthy endpoint is not write-locked on every delivery.
		if _, err := tx.Exec(ctx, `UPDATE webhook_endpoints SET status = 'enabled', failing_since = NULL WHERE id = $1 AND status <> 'disabled' AND (failing_since IS NOT NULL OR status = 'failing')`, d.EndpointID); err != nil {
			return err
		}
	} else {
		var endpointStatus string
		var failingSince *time.Time
		if err := tx.QueryRow(ctx, `SELECT status, failing_since FROM webhook_endpoints WHERE id = $1 FOR UPDATE`, d.EndpointID).Scan(&endpointStatus, &failingSince); err != nil {
			return fmt.Errorf("lock webhook endpoint: %w", err)
		}
		now := time.Now().UTC()
		if failingSince == nil {
			failingSince = &now
		}
		newEndpointStatus := "failing"
		if endpointStatus == "disabled" || !failingSince.Add(WebhookDisableAfter).After(now) {
			newEndpointStatus = "disabled"
		}
		if _, err := tx.Exec(ctx, `
			UPDATE webhook_endpoints
			SET failing_since = $2, status = $3
			WHERE id = $1`, d.EndpointID, failingSince, newEndpointStatus); err != nil {
			return err
		}
		if newEndpointStatus == "disabled" && endpointStatus != "disabled" {
			if err := insertEndpointDisabledEventTx(ctx, tx, d.ProjectID, d.EndpointID, failingSince); err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}

func insertEndpointDisabledEventTx(ctx context.Context, tx pgx.Tx, projectID, endpointID string, failingSince *time.Time) error {
	data := map[string]any{"detail": "Webhook endpoint disabled after five days of continuous failure."}
	if failingSince != nil {
		data["failing_since"] = failingSince.UTC().Format(time.RFC3339Nano)
	}
	_, err := insertEventTx(ctx, tx, projectID, "webhook.endpoint_disabled", "webhook_endpoint", endpointID, data)
	return err
}

// DisableOverdueWebhookEndpoints switches off endpoints whose failure window
// has elapsed even when no delivery is left to retry. The status transition and
// its event are one transaction, and the endpoint row lock makes the event once-only.
func (s *Store) DisableOverdueWebhookEndpoints(ctx context.Context) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	type overdueEndpoint struct {
		id           string
		projectID    string
		failingSince *time.Time
	}
	rows, err := tx.Query(ctx, `
		SELECT id, project_id, failing_since FROM webhook_endpoints
		WHERE status = 'failing' AND failing_since IS NOT NULL AND failing_since <= $1
		ORDER BY id
		FOR UPDATE SKIP LOCKED`, time.Now().UTC().Add(-WebhookDisableAfter))
	if err != nil {
		return fmt.Errorf("find overdue webhook endpoints: %w", err)
	}
	var overdue []overdueEndpoint
	for rows.Next() {
		var ep overdueEndpoint
		if err := rows.Scan(&ep.id, &ep.projectID, &ep.failingSince); err != nil {
			rows.Close()
			return fmt.Errorf("scan overdue webhook endpoint: %w", err)
		}
		overdue = append(overdue, ep)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, ep := range overdue {
		if _, err := tx.Exec(ctx, `UPDATE webhook_endpoints SET status = 'disabled' WHERE id = $1`, ep.id); err != nil {
			return fmt.Errorf("disable webhook endpoint: %w", err)
		}
	}
	for _, ep := range overdue {
		if err := insertEndpointDisabledEventTx(ctx, tx, ep.projectID, ep.id, ep.failingSince); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// BulkReplayFilter narrows a bulk webhook replay: an inclusive lower bound
// and an exclusive upper bound on created_at, and one delivery status.
type BulkReplayFilter struct {
	After  *time.Time
	Before *time.Time
	Status string
}

// ReplayWebhookDeliveries resets the oldest matching deliveries to this
// endpoint back to pending due now, at most limit of them, and reports how
// many matched in total before the cap. A dry run only counts. Repeating
// the call drains the rest oldest first; consumers dedupe on webhook-id.
func (s *Store) ReplayWebhookDeliveries(ctx context.Context, projectID, endpointID string, f BulkReplayFilter, limit int, dryRun bool) (matched, replayed int, err error) {
	args := []any{projectID, endpointID}
	where := "project_id = $1 AND endpoint_id = $2"
	if f.Status != "" {
		args = append(args, f.Status)
		where += fmt.Sprintf(" AND status = $%d", len(args))
	}
	if f.After != nil {
		args = append(args, *f.After)
		where += fmt.Sprintf(" AND created_at >= $%d", len(args))
	}
	if f.Before != nil {
		args = append(args, *f.Before)
		where += fmt.Sprintf(" AND created_at < $%d", len(args))
	}
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM webhook_deliveries WHERE `+where, args...).Scan(&matched); err != nil {
		return 0, 0, fmt.Errorf("count webhook deliveries for replay: %w", err)
	}
	if dryRun {
		return matched, 0, nil
	}
	args = append(args, limit)
	tag, err := s.db.Exec(ctx, `
		UPDATE webhook_deliveries SET status = 'pending', next_attempt_at = now(), updated_at = now()
		WHERE id IN (SELECT id FROM webhook_deliveries WHERE `+where+`
			ORDER BY created_at ASC, id ASC LIMIT $`+fmt.Sprint(len(args))+`)`, args...)
	if err != nil {
		return 0, 0, fmt.Errorf("replay webhook deliveries: %w", err)
	}
	return matched, int(tag.RowsAffected()), nil
}

func (s *Store) ReplayWebhookDelivery(ctx context.Context, projectID, deliveryID string) (WebhookDelivery, error) {
	tag, err := s.db.Exec(ctx, `
		UPDATE webhook_deliveries SET status = 'pending', next_attempt_at = now(), updated_at = now()
		WHERE project_id = $1 AND id = $2`, projectID, deliveryID)
	if err != nil {
		return WebhookDelivery{}, fmt.Errorf("replay webhook delivery: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return WebhookDelivery{}, ErrNotFound
	}
	return s.GetWebhookDelivery(ctx, projectID, deliveryID)
}
