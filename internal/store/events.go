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

type Event struct {
	ID          string
	ProjectID   string
	Type        string
	SubjectType string
	SubjectID   string
	Data        map[string]any
	CreatedAt   time.Time
	// ActorAPIKeyID/UserID snapshot who performed the action at insert
	// time; the names resolve by join at read (keys and users are never
	// deleted in practice, and SET NULL guards a genuine removal). Nil
	// for system events and rows stored before the columns existed.
	ActorAPIKeyID   *string
	ActorAPIKeyName *string
	ActorUserID     *string
	ActorUserName   *string
	// ActorIP is the peer IP of the request that performed the action,
	// snapshotted at insert time. Nil for system events and rows stored
	// before the column existed.
	ActorIP *string
}

// EventActor is the authenticated identity behind one request, snapped
// onto the events that request writes. Empty fields store NULL: an
// API-key request sets APIKeyID, a dashboard session sets UserID. IP is
// the request's peer IP (RemoteAddr host, never a forwarded header) for
// the audit log's "from where"; empty stores NULL.
type EventActor struct {
	APIKeyID string
	UserID   string
	IP       string
}

// firstActor resolves the optional trailing actor argument the
// high-caller create functions accept: omitted (tests, CLI, workers)
// means the recorded action has no human actor.
func firstActor(actors []EventActor) EventActor {
	if len(actors) == 0 {
		return EventActor{}
	}
	return actors[0]
}

func eventMatches(patterns []string, typ string) bool {
	for _, p := range patterns {
		if p == typ || p == "*" {
			return true
		}
		if strings.HasSuffix(p, ".*") && strings.HasPrefix(typ, strings.TrimSuffix(p, "*")) {
			return true
		}
	}
	return false
}

// insertEventTx is the system-event path: worker claims, outcomes and
// provider feedback carry no human actor, and must never inherit one
// derived from the subject (the claim writes email.queued too).
func insertEventTx(ctx context.Context, tx pgx.Tx, projectID, typ, subjectType, subjectID string, data map[string]any) (Event, error) {
	return insertEventActorTx(ctx, tx, projectID, typ, subjectType, subjectID, data, EventActor{})
}

func insertEventActorTx(ctx context.Context, tx pgx.Tx, projectID, typ, subjectType, subjectID string, data map[string]any, actor EventActor) (Event, error) {
	return insertEventRoutedTx(ctx, tx, projectID, typ, subjectType, subjectID, data, actor, "", false)
}

// insertEventRoutedTx is insertEventActorTx with the webhook fan-out
// narrowed for inbound routing rules: suppressFanout queues no deliveries
// (the store action), and a non-empty onlyEndpoint queues deliveries to
// that endpoint only (the webhook action). The event row is always
// written; callers that must emit no event simply do not call this.
func insertEventRoutedTx(ctx context.Context, tx pgx.Tx, projectID, typ, subjectType, subjectID string, data map[string]any, actor EventActor, onlyEndpoint string, suppressFanout bool) (Event, error) {
	if data == nil {
		data = map[string]any{}
	}
	e := Event{ID: id.New("ev"), ProjectID: projectID, Type: typ, SubjectType: subjectType, SubjectID: subjectID, Data: data}
	if actor.APIKeyID != "" {
		e.ActorAPIKeyID = &actor.APIKeyID
	}
	if actor.UserID != "" {
		e.ActorUserID = &actor.UserID
	}
	if actor.IP != "" {
		e.ActorIP = &actor.IP
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return Event{}, fmt.Errorf("event data: %w", err)
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO events (id, project_id, type, subject_type, subject_id, data, actor_api_key_id, actor_user_id, actor_ip)
		VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), NULLIF($8, ''), NULLIF($9, ''))
		RETURNING created_at`, e.ID, projectID, typ, subjectType, subjectID, string(raw), actor.APIKeyID, actor.UserID, actor.IP,
	).Scan(&e.CreatedAt)
	if err != nil {
		return Event{}, fmt.Errorf("insert event: %w", err)
	}

	// Fan out here, inside the same transaction as the state change. The
	// dispatcher only reads webhook_deliveries; no handler can forget to notify.
	type endpoint struct {
		id      string
		filters []string
	}
	var endpoints []endpoint
	if !suppressFanout {
		rows, err := tx.Query(ctx, `
			SELECT id, events FROM webhook_endpoints
			WHERE project_id = $1 AND status <> 'disabled'`, projectID)
		if err != nil {
			return Event{}, fmt.Errorf("event webhooks: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var ep endpoint
			if err := rows.Scan(&ep.id, &ep.filters); err != nil {
				return Event{}, fmt.Errorf("scan webhook endpoint: %w", err)
			}
			endpoints = append(endpoints, ep)
		}
		if err := rows.Err(); err != nil {
			return Event{}, err
		}
	}
	// The delivery body is fixed at insert time, so the actor names
	// resolve here in the fan-out transaction instead of by join at read
	// like the event API. A later rename does not rewrite queued bodies.
	var actorKeyName, actorUserName *string
	if len(endpoints) > 0 && actor.APIKeyID != "" {
		var name string
		err := tx.QueryRow(ctx, `SELECT name FROM api_keys WHERE id = $1`, actor.APIKeyID).Scan(&name)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return Event{}, fmt.Errorf("actor api key name: %w", err)
		}
		if err == nil {
			actorKeyName = &name
		}
	}
	if len(endpoints) > 0 && actor.UserID != "" {
		var name string
		err := tx.QueryRow(ctx, `SELECT name FROM users WHERE id = $1`, actor.UserID).Scan(&name)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return Event{}, fmt.Errorf("actor user name: %w", err)
		}
		if err == nil {
			actorUserName = &name
		}
	}
	for _, ep := range endpoints {
		if onlyEndpoint != "" && ep.id != onlyEndpoint {
			continue
		}
		if typ == "webhook.test" {
			if ep.id != subjectID {
				continue
			}
		} else if onlyEndpoint == "" && !eventMatches(ep.filters, typ) {
			continue
		}
		deliveryID := id.New("wd")
		body, err := json.Marshal(map[string]any{
			"type":        typ,
			"occurred_at": e.CreatedAt.UTC().Format(time.RFC3339Nano),
			"data": map[string]any{
				"event_id":           e.ID,
				"subject_type":       subjectType,
				"subject_id":         subjectID,
				"actor_api_key_id":   e.ActorAPIKeyID,
				"actor_api_key_name": actorKeyName,
				"actor_user_id":      e.ActorUserID,
				"actor_user_name":    actorUserName,
				"actor_ip":           e.ActorIP,
				"fields":             data,
			},
		})
		if err != nil {
			return Event{}, fmt.Errorf("webhook body: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO webhook_deliveries (id, project_id, endpoint_id, event_id, event_type, request_body)
			VALUES ($1, $2, $3, $4, $5, $6)`, deliveryID, projectID, ep.id, e.ID, typ, string(body)); err != nil {
			return Event{}, fmt.Errorf("queue webhook delivery: %w", err)
		}
	}
	return e, nil
}

// batchEventItem is one row insertEventsBatchTx writes. Field set mirrors
// insertEventRoutedTx: OnlyEndpoint narrows fan-out to one endpoint and
// SuppressFanout queues no deliveries (the event row still lands).
type batchEventItem struct {
	ProjectID      string
	Type           string
	SubjectType    string
	SubjectID      string
	Data           map[string]any
	Actor          EventActor
	OnlyEndpoint   string
	SuppressFanout bool
}

// insertEventsBatchTx inserts many events in one transaction with the
// endpoint fan-out queried once per affected project (and each distinct
// actor name resolved once), instead of once per event as
// insertEventRoutedTx does. Event rows go through one pgx batch and
// webhook deliveries through one UNNEST insert, so an 8-email outcome
// batch drops from dozens of round trips to a handful. Ordering is the
// caller's: returned events and their deliveries follow items order.
// Webhook bodies are byte-identical to the single-event path for the
// same inputs: same map shape marshalled the same way, same actor-name
// resolution, same endpoint matching (eventMatches, the webhook.test
// subject rule, onlyEndpoint/suppressFanout).
func insertEventsBatchTx(ctx context.Context, tx pgx.Tx, items []batchEventItem) ([]Event, error) {
	if len(items) == 0 {
		return nil, nil
	}
	events := make([]Event, len(items))
	raws := make([]string, len(items))
	batch := &pgx.Batch{}
	for i, it := range items {
		data := it.Data
		if data == nil {
			data = map[string]any{}
		}
		e := Event{ID: id.New("ev"), ProjectID: it.ProjectID, Type: it.Type, SubjectType: it.SubjectType, SubjectID: it.SubjectID, Data: data}
		if it.Actor.APIKeyID != "" {
			e.ActorAPIKeyID = &it.Actor.APIKeyID
		}
		if it.Actor.UserID != "" {
			e.ActorUserID = &it.Actor.UserID
		}
		if it.Actor.IP != "" {
			e.ActorIP = &it.Actor.IP
		}
		raw, err := json.Marshal(data)
		if err != nil {
			return nil, fmt.Errorf("event data: %w", err)
		}
		events[i] = e
		raws[i] = string(raw)
		batch.Queue(`
			INSERT INTO events (id, project_id, type, subject_type, subject_id, data, actor_api_key_id, actor_user_id, actor_ip)
			VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), NULLIF($8, ''), NULLIF($9, ''))
			RETURNING created_at`, e.ID, it.ProjectID, it.Type, it.SubjectType, it.SubjectID, string(raw), it.Actor.APIKeyID, it.Actor.UserID, it.Actor.IP)
	}
	results := tx.SendBatch(ctx, batch)
	for i := range events {
		if err := results.QueryRow().Scan(&events[i].CreatedAt); err != nil {
			_ = results.Close()
			return nil, fmt.Errorf("insert event: %w", err)
		}
	}
	if err := results.Close(); err != nil {
		return nil, fmt.Errorf("insert event batch: %w", err)
	}

	type endpoint struct {
		id      string
		filters []string
	}
	// One endpoint read per affected project that fans out at all.
	projects := map[string]bool{}
	for _, it := range items {
		if !it.SuppressFanout {
			projects[it.ProjectID] = true
		}
	}
	endpointsByProject := make(map[string][]endpoint, len(projects))
	for projectID := range projects {
		rows, err := tx.Query(ctx, `
			SELECT id, events FROM webhook_endpoints
			WHERE project_id = $1 AND status <> 'disabled'`, projectID)
		if err != nil {
			return nil, fmt.Errorf("event webhooks: %w", err)
		}
		var eps []endpoint
		for rows.Next() {
			var ep endpoint
			if err := rows.Scan(&ep.id, &ep.filters); err != nil {
				rows.Close()
				return nil, fmt.Errorf("scan webhook endpoint: %w", err)
			}
			eps = append(eps, ep)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		endpointsByProject[projectID] = eps
	}

	// Actor names resolve once per distinct actor id, and only when some
	// endpoint will actually receive a delivery for that actor's events.
	keyNames := map[string]*string{}
	userNames := map[string]*string{}
	resolveKey := func(actorID string) (*string, error) {
		if actorID == "" {
			return nil, nil
		}
		if name, ok := keyNames[actorID]; ok {
			return name, nil
		}
		var name string
		err := tx.QueryRow(ctx, `SELECT name FROM api_keys WHERE id = $1`, actorID).Scan(&name)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("actor api key name: %w", err)
		}
		var out *string
		if err == nil {
			out = &name
		}
		keyNames[actorID] = out
		return out, nil
	}
	resolveUser := func(actorID string) (*string, error) {
		if actorID == "" {
			return nil, nil
		}
		if name, ok := userNames[actorID]; ok {
			return name, nil
		}
		var name string
		err := tx.QueryRow(ctx, `SELECT name FROM users WHERE id = $1`, actorID).Scan(&name)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("actor user name: %w", err)
		}
		var out *string
		if err == nil {
			out = &name
		}
		userNames[actorID] = out
		return out, nil
	}

	var dIDs, dProjects, dEndpoints, dEvents, dTypes, dBodies []string
	for i, it := range items {
		if it.SuppressFanout {
			continue
		}
		eps := endpointsByProject[it.ProjectID]
		if len(eps) == 0 {
			continue
		}
		e := events[i]
		actorKeyName, err := resolveKey(it.Actor.APIKeyID)
		if err != nil {
			return nil, err
		}
		actorUserName, err := resolveUser(it.Actor.UserID)
		if err != nil {
			return nil, err
		}
		data := it.Data
		if data == nil {
			data = map[string]any{}
		}
		for _, ep := range eps {
			if it.OnlyEndpoint != "" && ep.id != it.OnlyEndpoint {
				continue
			}
			if it.Type == "webhook.test" {
				if ep.id != it.SubjectID {
					continue
				}
			} else if it.OnlyEndpoint == "" && !eventMatches(ep.filters, it.Type) {
				continue
			}
			body, err := json.Marshal(map[string]any{
				"type":        it.Type,
				"occurred_at": e.CreatedAt.UTC().Format(time.RFC3339Nano),
				"data": map[string]any{
					"event_id":           e.ID,
					"subject_type":       it.SubjectType,
					"subject_id":         it.SubjectID,
					"actor_api_key_id":   e.ActorAPIKeyID,
					"actor_api_key_name": actorKeyName,
					"actor_user_id":      e.ActorUserID,
					"actor_user_name":    actorUserName,
					"actor_ip":           e.ActorIP,
					"fields":             data,
				},
			})
			if err != nil {
				return nil, fmt.Errorf("webhook body: %w", err)
			}
			dIDs = append(dIDs, id.New("wd"))
			dProjects = append(dProjects, it.ProjectID)
			dEndpoints = append(dEndpoints, ep.id)
			dEvents = append(dEvents, e.ID)
			dTypes = append(dTypes, it.Type)
			dBodies = append(dBodies, string(body))
		}
	}
	if len(dIDs) > 0 {
		if _, err := tx.Exec(ctx, `
			INSERT INTO webhook_deliveries (id, project_id, endpoint_id, event_id, event_type, request_body)
			SELECT * FROM UNNEST($1::text[], $2::text[], $3::text[], $4::text[], $5::text[], $6::text[])`,
			dIDs, dProjects, dEndpoints, dEvents, dTypes, dBodies); err != nil {
			return nil, fmt.Errorf("queue webhook deliveries: %w", err)
		}
	}
	return events, nil
}

// EnsureEventPartitions creates the monthly events partitions for the
// current and next month (UTC) if missing, so inserts land in a dated
// partition rather than events_default. Partition names and bounds are
// derived only from `now` formatted here, never from user input.
func (s *Store) EnsureEventPartitions(ctx context.Context, now time.Time) error {
	month := time.Date(now.UTC().Year(), now.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 2; i++ {
		from := month.AddDate(0, i, 0)
		to := from.AddDate(0, 1, 0)
		name := fmt.Sprintf("events_%04d_%02d", from.Year(), from.Month())
		if _, err := s.db.Exec(ctx, fmt.Sprintf(
			`CREATE TABLE IF NOT EXISTS %s PARTITION OF events FOR VALUES FROM ('%s') TO ('%s')`,
			name, from.Format("2006-01-02"), to.Format("2006-01-02"))); err != nil {
			return fmt.Errorf("create events partition %s: %w", name, err)
		}
	}
	return nil
}

// RecordEvent appends one immutable event and queues matching webhook deliveries atomically.
func (s *Store) RecordEvent(ctx context.Context, projectID, typ, subjectType, subjectID string, data map[string]any) (Event, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Event{}, err
	}
	defer tx.Rollback(ctx)
	e, err := insertEventTx(ctx, tx, projectID, typ, subjectType, subjectID, data)
	if err != nil {
		return Event{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Event{}, fmt.Errorf("commit event: %w", err)
	}
	return e, nil
}

const eventColumns = `e.id, e.type, e.subject_type, e.subject_id, e.data, e.created_at, e.actor_api_key_id, k.name, e.actor_user_id, u.name, e.actor_ip`

const eventJoins = `FROM events e
		LEFT JOIN api_keys k ON k.id = e.actor_api_key_id
		LEFT JOIN users u ON u.id = e.actor_user_id`

func scanEvent(row pgx.Row) (Event, error) {
	var e Event
	var raw []byte
	err := row.Scan(&e.ID, &e.Type, &e.SubjectType, &e.SubjectID, &raw, &e.CreatedAt, &e.ActorAPIKeyID, &e.ActorAPIKeyName, &e.ActorUserID, &e.ActorUserName, &e.ActorIP)
	if err != nil {
		return Event{}, err
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &e.Data); err != nil {
			return Event{}, fmt.Errorf("event data json: %w", err)
		}
	}
	if e.Data == nil {
		e.Data = map[string]any{}
	}
	return e, nil
}

// GetEvent reads one event by id within a project.
func (s *Store) GetEvent(ctx context.Context, projectID, eventID string) (Event, error) {
	row := s.db.QueryRow(ctx, `
		SELECT `+eventColumns+`
		`+eventJoins+` WHERE e.project_id = $1 AND e.id = $2`, projectID, eventID)
	e, err := scanEvent(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Event{}, ErrNotFound
		}
		return Event{}, fmt.Errorf("get event: %w", err)
	}
	return e, nil
}

// ListEventsAfter returns up to limit events oldest first with seq after
// the `after` event id (all of them when after is empty), for the SSE
// stream's poll loop. The typ filter keeps the ListEvents `prefix.*`
// shape. Resume compares seq, the insertion order, like ListEvents paging:
// ids minted in one millisecond sort randomly, so an id comparison could
// skip or reorder same-millisecond events. An after id the project does
// not know is ErrInvalidCursor, so a resume cursor from another project
// cannot silently replay or skip this project's log.
func (s *Store) ListEventsAfter(ctx context.Context, projectID, subjectID, typ, after string, limit int) ([]Event, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{projectID}
	where := "e.project_id = $1"
	if subjectID != "" {
		args = append(args, subjectID)
		where += fmt.Sprintf(" AND e.subject_id = $%d", len(args))
	}
	if typ != "" {
		if strings.HasSuffix(typ, ".*") {
			args = append(args, strings.TrimSuffix(typ, "*"))
			where += fmt.Sprintf(" AND starts_with(e.type, $%d)", len(args))
		} else {
			args = append(args, typ)
			where += fmt.Sprintf(" AND e.type = $%d", len(args))
		}
	}
	if after != "" {
		// The cursor stays the public event id; resume compares seq, the
		// insertion order, because ids minted in one millisecond sort randomly.
		var seq int64
		if err := s.db.QueryRow(ctx, `SELECT seq FROM events WHERE project_id = $1 AND id = $2`, projectID, after).Scan(&seq); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, ErrInvalidCursor
			}
			return nil, err
		}
		args = append(args, seq)
		where += fmt.Sprintf(" AND e.seq > $%d", len(args))
	}
	args = append(args, limit)
	rows, err := s.db.Query(ctx, `
		SELECT `+eventColumns+`
		`+eventJoins+` WHERE `+where+`
		ORDER BY e.seq ASC LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, fmt.Errorf("list events after: %w", err)
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, fmt.Errorf("scan event: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// LatestEventID is the newest event id in the project, or "" when it has
// none. The stream handler snapshots it so a fresh connection tails live
// events instead of replaying the whole log.
func (s *Store) LatestEventID(ctx context.Context, projectID string) (string, error) {
	var id string
	err := s.db.QueryRow(ctx, `SELECT id FROM events WHERE project_id = $1 ORDER BY seq DESC LIMIT 1`, projectID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("latest event: %w", err)
	}
	return id, nil
}

// ListEvents pages newest first, or oldest first when subjectID is set. A
// typ of "prefix.*" matches every type under the prefix (the webhook filter
// shape); any other typ matches exactly.
func (s *Store) ListEvents(ctx context.Context, projectID, subjectID, typ, cursor string, limit int) ([]Event, string, error) {
	return s.ListEventsMode(ctx, projectID, subjectID, typ, "", cursor, limit)
}

// ListEventsMode is ListEvents with an optional mode filter ("live" | "test").
// In test mode only test-mode email events, email.test, voice.test, and
// sms.test are returned so live traffic never leaks under Test mode.
func (s *Store) ListEventsMode(ctx context.Context, projectID, subjectID, typ, mode, cursor string, limit int) ([]Event, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{projectID}
	where := "e.project_id = $1"
	if mode == "test" {
		where += ` AND (e.type IN ('email.test', 'voice.test', 'sms.test') OR (e.subject_type = 'email' AND EXISTS (SELECT 1 FROM emails em WHERE em.id = e.subject_id AND em.project_id = $1 AND em.mode = 'test')))`
	} else if mode == "live" {
		where += ` AND e.type NOT IN ('email.test', 'voice.test', 'sms.test') AND (e.subject_type <> 'email' OR EXISTS (SELECT 1 FROM emails em WHERE em.id = e.subject_id AND em.project_id = $1 AND em.mode = 'live'))`
	}
	if subjectID != "" {
		args = append(args, subjectID)
		where += fmt.Sprintf(" AND e.subject_id = $%d", len(args))
	}
	if typ != "" {
		if strings.HasSuffix(typ, ".*") {
			args = append(args, strings.TrimSuffix(typ, "*"))
			where += fmt.Sprintf(" AND starts_with(type, $%d)", len(args))
		} else {
			args = append(args, typ)
			where += fmt.Sprintf(" AND type = $%d", len(args))
		}
	}
	asc := subjectID != ""
	if cursor != "" {
		// The cursor stays the public event id; paging compares seq, the
		// insertion order, because ids minted in one millisecond sort randomly.
		var seq int64
		err := s.db.QueryRow(ctx, `SELECT seq FROM events WHERE project_id = $1 AND id = $2`, projectID, cursor).Scan(&seq)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, "", ErrInvalidCursor
		}
		if err != nil {
			return nil, "", err
		}
		args = append(args, seq)
		if asc {
			where += fmt.Sprintf(" AND e.seq > $%d", len(args))
		} else {
			where += fmt.Sprintf(" AND e.seq < $%d", len(args))
		}
	}
	dir := "DESC"
	if asc {
		dir = "ASC"
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(ctx, `
		SELECT `+eventColumns+`
		`+eventJoins+` WHERE `+where+`
		ORDER BY e.seq `+dir+` LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, "", fmt.Errorf("list events: %w", err)
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, "", fmt.Errorf("scan event: %w", err)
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
	return out, next, nil
}
