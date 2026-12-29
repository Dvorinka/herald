package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/campaign"
	"github.com/Dvorinka/herald/internal/id"
)

// ErrBroadcastState means the requested action does not fit the
// broadcast's current status (answered 409).
var ErrBroadcastState = errors.New("broadcast state conflict")

type Broadcast struct {
	ID          string
	ProjectID   string
	Name        string
	TemplateID  string
	From        string
	SegmentID   *string
	TopicID     *string
	Status      string
	Warning     *string
	ScheduledAt *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
	// UTM tags the campaign's web links; ThrottlePerHour spreads fan-out.
	UTM             *campaign.UTM
	ThrottlePerHour *int
	// PauseReason is set when herald paused the broadcast by itself.
	PauseReason     *string
	GuardCheckedAt  *time.Time
	GuardOverridden bool
}

// Reasons herald pauses a broadcast by itself.
const (
	PauseQuota        = "org_quota_exceeded"
	PauseProjectQuota = "project_quota_exceeded"
	PauseComplaint    = "complaint_rate"
	PauseBounce       = "bounce_rate"
	PauseChecks       = "checks_failed"
)

type BroadcastStats struct {
	Recipients    int
	Suppressed    int
	Failed        int
	Pending       int
	Sent          int
	Delivered     int
	Bounced       int
	Complained    int
	Unsubscribed  int
	Opened        int
	Clicked       int
	UniqueOpened  int
	UniqueClicked int
}

const broadcastColumns = `id, project_id, name, template_id, from_address, segment_id, topic_id, status, warning, scheduled_at, created_at, updated_at,
	utm, throttle_per_hour, pause_reason, guard_checked_at, guard_overridden`

func scanBroadcast(row pgx.Row) (Broadcast, error) {
	var b Broadcast
	err := row.Scan(&b.ID, &b.ProjectID, &b.Name, &b.TemplateID, &b.From, &b.SegmentID, &b.TopicID,
		&b.Status, &b.Warning, &b.ScheduledAt, &b.CreatedAt, &b.UpdatedAt,
		&b.UTM, &b.ThrottlePerHour, &b.PauseReason, &b.GuardCheckedAt, &b.GuardOverridden)
	return b, err
}

// BroadcastOptions are the campaign extras of a new broadcast.
type BroadcastOptions struct {
	UTM             *campaign.UTM
	ThrottlePerHour *int
}

func (s *Store) CreateBroadcast(ctx context.Context, projectID, name, templateID, from string, segmentID, topicID *string, scheduledAt *time.Time, warning string, opts ...BroadcastOptions) (Broadcast, error) {
	var opt BroadcastOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	status := "draft"
	if scheduledAt != nil && scheduledAt.After(time.Now()) {
		status = "scheduled"
	}
	b := Broadcast{ID: id.New("bc"), ProjectID: projectID, Name: name, TemplateID: templateID, From: from,
		SegmentID: segmentID, TopicID: topicID, Status: status, ScheduledAt: scheduledAt,
		UTM: opt.UTM, ThrottlePerHour: opt.ThrottlePerHour}
	var warningArg *string
	if warning != "" {
		b.Warning = &warning
		warningArg = &warning
	}
	if err := s.db.QueryRow(ctx, `
		INSERT INTO broadcasts (id, project_id, name, template_id, from_address, segment_id, topic_id, status, scheduled_at, warning, utm, throttle_per_hour)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING created_at, updated_at`,
		b.ID, projectID, name, templateID, from, segmentID, topicID, status, scheduledAt, warningArg, opt.UTM, opt.ThrottlePerHour,
	).Scan(&b.CreatedAt, &b.UpdatedAt); err != nil {
		return Broadcast{}, fmt.Errorf("create broadcast: %w", err)
	}
	return b, nil
}

// BroadcastPatch is the partial update accepted by UpdateBroadcast. The
// Set* flags distinguish "leave unchanged" from "set or clear to nil".
type BroadcastPatch struct {
	Name            *string
	From            *string
	SetSegment      bool
	SegmentID       *string
	SetTopic        bool
	TopicID         *string
	TemplateID      *string
	SetUTM          bool
	UTM             *campaign.UTM
	SetThrottle     bool
	ThrottlePerHour *int
	// SetSchedule moves the start; a nil ScheduledAt returns it to a draft.
	SetSchedule bool
	ScheduledAt *time.Time
	// DraftOnly refuses broadcasts that already started (ErrBroadcastState).
	DraftOnly bool
}

// UpdateBroadcast applies a partial update to one broadcast and returns the
// fresh row with its stats.
func (s *Store) UpdateBroadcast(ctx context.Context, projectID, broadcastID string, patch BroadcastPatch) (Broadcast, BroadcastStats, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Broadcast{}, BroadcastStats{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	b, err := scanBroadcast(tx.QueryRow(ctx, `SELECT `+broadcastColumns+` FROM broadcasts WHERE project_id = $1 AND id = $2 FOR UPDATE`, projectID, broadcastID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Broadcast{}, BroadcastStats{}, ErrNotFound
	}
	if err != nil {
		return Broadcast{}, BroadcastStats{}, fmt.Errorf("read broadcast: %w", err)
	}
	if patch.DraftOnly && b.Status != "draft" && b.Status != "scheduled" {
		return Broadcast{}, BroadcastStats{}, ErrBroadcastState
	}
	if patch.TemplateID != nil {
		b.TemplateID = *patch.TemplateID
	}
	if patch.SetUTM {
		b.UTM = patch.UTM
	}
	if patch.SetThrottle {
		b.ThrottlePerHour = patch.ThrottlePerHour
	}
	if patch.SetSchedule {
		b.ScheduledAt, b.Status = patch.ScheduledAt, "draft"
		if patch.ScheduledAt != nil {
			b.Status = "scheduled"
		}
	}
	if patch.Name != nil {
		b.Name = *patch.Name
	}
	if patch.From != nil {
		b.From = *patch.From
	}
	if patch.SetSegment {
		b.SegmentID = patch.SegmentID
	}
	if patch.SetTopic {
		b.TopicID = patch.TopicID
	}
	if err := tx.QueryRow(ctx, `
		UPDATE broadcasts SET name = $2, from_address = $3, segment_id = $4, topic_id = $5,
			template_id = $7, utm = $8, throttle_per_hour = $9, scheduled_at = $10, status = $11, updated_at = now()
		WHERE project_id = $1 AND id = $6 RETURNING updated_at`,
		projectID, b.Name, b.From, b.SegmentID, b.TopicID, b.ID,
		b.TemplateID, b.UTM, b.ThrottlePerHour, b.ScheduledAt, b.Status).Scan(&b.UpdatedAt); err != nil {
		return Broadcast{}, BroadcastStats{}, fmt.Errorf("update broadcast: %w", err)
	}
	st, err := s.broadcastStats(ctx, tx, b.ID)
	if err != nil {
		return Broadcast{}, BroadcastStats{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Broadcast{}, BroadcastStats{}, fmt.Errorf("commit broadcast update: %w", err)
	}
	return b, st, nil
}

// ScheduleBroadcast sets (or moves) a draft/scheduled broadcast's scheduled
// time; the outbox fan-out loop starts it when due.
func (s *Store) ScheduleBroadcast(ctx context.Context, projectID, broadcastID string, scheduledAt time.Time) (Broadcast, BroadcastStats, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Broadcast{}, BroadcastStats{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	b, err := scanBroadcast(tx.QueryRow(ctx, `SELECT `+broadcastColumns+` FROM broadcasts WHERE project_id = $1 AND id = $2 FOR UPDATE`, projectID, broadcastID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Broadcast{}, BroadcastStats{}, ErrNotFound
	}
	if err != nil {
		return Broadcast{}, BroadcastStats{}, fmt.Errorf("read broadcast: %w", err)
	}
	if b.Status != "draft" && b.Status != "scheduled" {
		return Broadcast{}, BroadcastStats{}, ErrBroadcastState
	}
	at := scheduledAt.UTC()
	if err := tx.QueryRow(ctx, `
		UPDATE broadcasts SET status = 'scheduled', scheduled_at = $2, updated_at = now()
		WHERE project_id = $1 AND id = $3 RETURNING updated_at`, projectID, at, b.ID).Scan(&b.UpdatedAt); err != nil {
		return Broadcast{}, BroadcastStats{}, fmt.Errorf("schedule broadcast: %w", err)
	}
	b.Status = "scheduled"
	b.ScheduledAt = &at
	st, err := s.broadcastStats(ctx, tx, b.ID)
	if err != nil {
		return Broadcast{}, BroadcastStats{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Broadcast{}, BroadcastStats{}, fmt.Errorf("commit broadcast schedule: %w", err)
	}
	return b, st, nil
}

// DeleteBroadcast removes one broadcast row (and its send ledger via cascade).
func (s *Store) DeleteBroadcast(ctx context.Context, projectID, broadcastID string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM broadcasts WHERE project_id = $1 AND id = $2`, projectID, broadcastID)
	if err != nil {
		return fmt.Errorf("delete broadcast: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// MaxBroadcastRecipientsForSegment returns the largest fan-out ledger size
// among previous broadcasts to the same segment (0 when none ran yet).
func (s *Store) MaxBroadcastRecipientsForSegment(ctx context.Context, projectID, segmentID string) (int, error) {
	var n int
	if err := s.db.QueryRow(ctx, `
		SELECT coalesce(max(cnt), 0) FROM (
			SELECT count(*) AS cnt FROM broadcasts b
			JOIN broadcast_sends bs ON bs.broadcast_id = b.id
			WHERE b.project_id = $1 AND b.segment_id = $2
			GROUP BY b.id
		) per_broadcast`, projectID, segmentID).Scan(&n); err != nil {
		return 0, fmt.Errorf("previous broadcast size: %w", err)
	}
	return n, nil
}

// broadcastOptOutSQL matches a ledger row (bs) whose contact opted out after
// the send, unless the opt-out names another broadcast as its cause.
const broadcastOptOutSQL = `EXISTS (
	SELECT 1 FROM events o WHERE o.subject_id = bs.contact_id AND o.type = 'contact.unsubscribed'
		AND o.created_at >= bs.created_at AND bs.status = 'queued'
		AND coalesce(o.data->>'broadcast_id', bs.broadcast_id) = bs.broadcast_id)`

func (s *Store) broadcastStats(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, broadcastID string) (BroadcastStats, error) {
	var st BroadcastStats
	err := q.QueryRow(ctx, `
		SELECT
			count(*),
			count(*) FILTER (WHERE bs.status = 'suppressed'),
			count(*) FILTER (WHERE bs.status = 'failed'),
			count(*) FILTER (WHERE e.status IN ('queued', 'sending', 'scheduled', 'delayed')),
			count(*) FILTER (WHERE e.status = 'sent'),
			count(*) FILTER (WHERE e.status = 'delivered'),
			count(*) FILTER (WHERE e.status = 'bounced'),
			count(*) FILTER (WHERE e.status = 'complained')
		FROM broadcast_sends bs LEFT JOIN emails e ON e.id = bs.email_id
		WHERE bs.broadcast_id = $1`, broadcastID,
	).Scan(&st.Recipients, &st.Suppressed, &st.Failed, &st.Pending, &st.Sent, &st.Delivered, &st.Bounced, &st.Complained)
	if err != nil {
		return BroadcastStats{}, fmt.Errorf("broadcast stats: %w", err)
	}
	// Engagement joins the ledger to the immutable event log. Opens and
	// clicks count human events only (bot-flagged hits excluded).
	err = q.QueryRow(ctx, `
		SELECT
			(SELECT count(*) FROM broadcast_sends bs WHERE bs.broadcast_id = $1 AND `+broadcastOptOutSQL+`),
			count(*) FILTER (WHERE ev.type = 'email.opened'),
			count(*) FILTER (WHERE ev.type = 'email.clicked'),
			count(DISTINCT ev.subject_id) FILTER (WHERE ev.type = 'email.opened'),
			count(DISTINCT ev.subject_id) FILTER (WHERE ev.type = 'email.clicked')
		FROM events ev JOIN broadcast_sends bs ON bs.email_id = ev.subject_id
		WHERE bs.broadcast_id = $1 AND ev.type IN ('email.opened', 'email.clicked')
			AND coalesce(ev.data->>'bot', 'false') <> 'true'`,
		broadcastID,
	).Scan(&st.Unsubscribed, &st.Opened, &st.Clicked, &st.UniqueOpened, &st.UniqueClicked)
	if err != nil {
		return BroadcastStats{}, fmt.Errorf("broadcast stats: %w", err)
	}
	return st, nil
}

func (s *Store) GetBroadcast(ctx context.Context, projectID, broadcastID string) (Broadcast, BroadcastStats, error) {
	b, err := scanBroadcast(s.db.QueryRow(ctx, `SELECT `+broadcastColumns+` FROM broadcasts WHERE project_id = $1 AND id = $2`, projectID, broadcastID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Broadcast{}, BroadcastStats{}, ErrNotFound
	}
	if err != nil {
		return Broadcast{}, BroadcastStats{}, fmt.Errorf("read broadcast: %w", err)
	}
	st, err := s.broadcastStats(ctx, s.db, broadcastID)
	return b, st, err
}

func (s *Store) ListBroadcasts(ctx context.Context, projectID string) ([]Broadcast, []BroadcastStats, error) {
	rows, err := s.db.Query(ctx, `SELECT `+broadcastColumns+` FROM broadcasts WHERE project_id = $1 ORDER BY created_at DESC, id DESC`, projectID)
	if err != nil {
		return nil, nil, fmt.Errorf("list broadcasts: %w", err)
	}
	defer rows.Close()
	var out []Broadcast
	for rows.Next() {
		b, err := scanBroadcast(rows)
		if err != nil {
			return nil, nil, fmt.Errorf("scan broadcast: %w", err)
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	stats := make([]BroadcastStats, len(out))
	for i := range out {
		if stats[i], err = s.broadcastStats(ctx, s.db, out[i].ID); err != nil {
			return nil, nil, err
		}
	}
	return out, stats, nil
}

// TransitionBroadcast applies start/pause/resume/cancel. A manual start
// writes broadcast.started here; a scheduled broadcast writes it when the
// fan-out loop picks it up. Pause and resume write no event (the catalog
// has only started/completed).
func (s *Store) TransitionBroadcast(ctx context.Context, projectID, broadcastID, action string, actor EventActor) (Broadcast, BroadcastStats, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Broadcast{}, BroadcastStats{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	b, err := scanBroadcast(tx.QueryRow(ctx, `SELECT `+broadcastColumns+` FROM broadcasts WHERE project_id = $1 AND id = $2 FOR UPDATE`, projectID, broadcastID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Broadcast{}, BroadcastStats{}, ErrNotFound
	}
	if err != nil {
		return Broadcast{}, BroadcastStats{}, fmt.Errorf("read broadcast: %w", err)
	}
	var next string
	switch action {
	case "start":
		if b.Status == "draft" || b.Status == "scheduled" {
			next = "sending"
		}
	case "pause":
		if b.Status == "sending" {
			next = "paused"
		}
	case "resume":
		if b.Status == "paused" {
			next = "sending"
		}
	case "cancel":
		switch b.Status {
		case "draft", "scheduled", "sending", "paused":
			next = "canceled"
		}
	}
	if next == "" {
		return Broadcast{}, BroadcastStats{}, ErrBroadcastState
	}
	// Resuming after a reputation pause is the operator's decision to go on,
	// so the guard does not stop the same broadcast twice.
	overridden := b.GuardOverridden
	if action == "resume" && b.PauseReason != nil && (*b.PauseReason == PauseComplaint || *b.PauseReason == PauseBounce) {
		overridden = true
	}
	b.PauseReason, b.GuardOverridden = nil, overridden
	if err := tx.QueryRow(ctx, `
		UPDATE broadcasts SET status = $2, updated_at = now(), pause_reason = NULL, next_batch_at = NULL, guard_overridden = $3
		WHERE id = $1 RETURNING updated_at`,
		broadcastID, next, overridden).Scan(&b.UpdatedAt); err != nil {
		return Broadcast{}, BroadcastStats{}, fmt.Errorf("transition broadcast: %w", err)
	}
	b.Status = next
	if action == "start" {
		if _, err := insertEventActorTx(ctx, tx, projectID, "broadcast.started", "broadcast", b.ID,
			map[string]any{"name": b.Name}, actor); err != nil {
			return Broadcast{}, BroadcastStats{}, err
		}
	}
	st, err := s.broadcastStats(ctx, tx, broadcastID)
	if err != nil {
		return Broadcast{}, BroadcastStats{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Broadcast{}, BroadcastStats{}, fmt.Errorf("commit broadcast transition: %w", err)
	}
	return b, st, nil
}

const fanOutBatch = 100

// FanOutOptions carries the public-page configuration fan-out needs:
// when PublicURL and TokenKey are set, sends include RFC 8058 one-click
// unsubscribe headers (and an unsubscribe_url template variable).
type FanOutOptions struct {
	PublicURL string
	TokenKey  []byte
}

// FanOutBroadcastOnce claims the oldest due broadcast and prepares one
// batch of sends in a single transaction: suppressed, opted-out and
// frequency-capped contacts are recorded without an email, render failures
// are recorded as failed, and everyone else gets a real queued email through
// the shared create path (so suppressions, events, and the outbox all behave
// as for API sends). It reports whether a broadcast was claimed.
func (s *Store) FanOutBroadcastOnce(ctx context.Context, opts FanOutOptions) (bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	b, err := scanBroadcast(tx.QueryRow(ctx, `
		SELECT `+broadcastColumns+` FROM broadcasts
		WHERE (status = 'sending' AND (next_batch_at IS NULL OR next_batch_at <= now()))
			OR (status = 'scheduled' AND scheduled_at <= now())
		ORDER BY coalesce(scheduled_at, created_at), id
		LIMIT 1 FOR UPDATE SKIP LOCKED`))
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim broadcast: %w", err)
	}
	settings, err := readCampaignSettings(ctx, tx, b.ProjectID, "")
	if err != nil {
		return false, err
	}
	if b.Status == "scheduled" {
		if settings.RequireChecks {
			pre, err := s.broadcastPreflight(ctx, tx, b, settings, opts)
			if err != nil {
				return false, err
			}
			if failed := pre.Failed(); len(failed) > 0 {
				return s.pauseBroadcastTx(ctx, tx, b, PauseChecks, map[string]any{"checks": failed})
			}
		}
		if err := tx.QueryRow(ctx, `UPDATE broadcasts SET status = 'sending', updated_at = now() WHERE id = $1 RETURNING updated_at`, b.ID).Scan(&b.UpdatedAt); err != nil {
			return false, fmt.Errorf("start scheduled broadcast: %w", err)
		}
		b.Status = "sending"
		if _, err := insertEventActorTx(ctx, tx, b.ProjectID, "broadcast.started", "broadcast", b.ID, map[string]any{"name": b.Name}, EventActor{}); err != nil {
			return false, err
		}
	}
	if settings.Guard && !b.GuardOverridden && (b.GuardCheckedAt == nil || time.Since(*b.GuardCheckedAt) > guardInterval) {
		reason, detail, err := s.checkBroadcastGuard(ctx, tx, b)
		if err != nil {
			return false, err
		}
		if reason != "" {
			return s.pauseBroadcastTx(ctx, tx, b, reason, detail)
		}
	}

	where, args, ok, err := broadcastAudience(ctx, tx, b)
	if err != nil {
		return false, err
	}
	if !ok {
		// The segment is gone or unreadable: nobody can be matched.
		return s.completeBroadcastTx(ctx, tx, b)
	}
	batch, wait := fanOutBatch, time.Duration(0)
	if b.ThrottlePerHour != nil {
		// About one batch a minute keeps the pace smooth.
		batch = min(fanOutBatch, max(1, *b.ThrottlePerHour/60))
		wait = time.Duration(float64(batch) / float64(*b.ThrottlePerHour) * float64(time.Hour))
	}
	args = append(args, b.ID)
	where += fmt.Sprintf(" AND NOT EXISTS (SELECT 1 FROM broadcast_sends bs WHERE bs.broadcast_id = $%d AND bs.contact_id = c.id)", len(args))
	skip, args := skipReasonSQL(settings, b.ID, args)
	args = append(args, batch)

	rows, err := tx.Query(ctx, `
		SELECT c.id, c.email_address, c.properties, `+skip+`
		FROM contacts c WHERE `+where+` ORDER BY c.id ASC LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return false, fmt.Errorf("broadcast audience: %w", err)
	}
	type target struct {
		id         string
		email      string
		properties json.RawMessage
		skip       string
	}
	var targets []target
	for rows.Next() {
		var t target
		if err := rows.Scan(&t.id, &t.email, &t.properties, &t.skip); err != nil {
			rows.Close()
			return false, fmt.Errorf("scan broadcast contact: %w", err)
		}
		targets = append(targets, t)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return false, err
	}
	rows.Close()

	if len(targets) == 0 {
		return s.completeBroadcastTx(ctx, tx, b)
	}

	// Pin the template version this batch renders from.
	tpl, version, err := s.broadcastTemplate(ctx, tx, b)
	if errors.Is(err, ErrNotFound) {
		// Template deleted mid-send: stop fan-out rather than spin.
		return s.completeBroadcastTx(ctx, tx, b)
	}
	if err != nil {
		return false, err
	}

	usage, err := organizationUsage(ctx, tx, b.ProjectID)
	if err != nil {
		return false, err
	}
	projectUsage, err := projectMonthlyUsage(ctx, tx, b.ProjectID)
	if err != nil {
		return false, err
	}
	for _, t := range targets {
		if t.skip != "" {
			if _, err := tx.Exec(ctx, `INSERT INTO broadcast_sends (broadcast_id, contact_id, status, detail) VALUES ($1, $2, 'suppressed', $3)`, b.ID, t.id, t.skip); err != nil {
				return false, fmt.Errorf("record suppressed send: %w", err)
			}
			continue
		}
		vars := FlattenProperties(t.properties)
		vars["email"] = t.email
		out, headers, rerr := renderBroadcast(b, tpl, settings, vars, broadcastLinks(b, t.id, opts), opts)
		if rerr != nil {
			detail := rerr.Error()
			if len(detail) > 300 {
				detail = detail[:300]
			}
			if _, err := tx.Exec(ctx, `INSERT INTO broadcast_sends (broadcast_id, contact_id, status, detail) VALUES ($1, $2, 'failed', $3)`, b.ID, t.id, detail); err != nil {
				return false, fmt.Errorf("record failed send: %w", err)
			}
			continue
		}
		// Keep the remaining audience unclaimed so an operator can resume
		// after raising the limit or waiting for the next UTC month.
		if projectUsage.Limit != nil && projectUsage.Used >= *projectUsage.Limit {
			return s.pauseBroadcastTx(ctx, tx, b, PauseProjectQuota, nil)
		}
		if usage.Limit != nil && usage.Used >= *usage.Limit {
			return s.pauseBroadcastTx(ctx, tx, b, PauseQuota, nil)
		}
		tid, ver := b.TemplateID, version
		e, _, err := s.createEmailTx(ctx, tx, CreateEmailInput{
			ProjectID: b.ProjectID, Sender: b.From, Subject: out.Subject, HTML: out.HTML, Text: out.Text,
			Headers:    headers,
			Tags:       map[string]string{"broadcast": b.ID},
			To:         []string{t.email},
			TemplateID: &tid, TemplateVersion: &ver, Variables: vars,
		})
		if err != nil {
			return false, fmt.Errorf("queue broadcast email: %w", err)
		}
		usage.Used++
		projectUsage.Used++
		if _, err := tx.Exec(ctx, `INSERT INTO broadcast_sends (broadcast_id, contact_id, email_id, status) VALUES ($1, $2, $3, 'queued')`, b.ID, t.id, e.ID); err != nil {
			return false, fmt.Errorf("record broadcast send: %w", err)
		}
	}

	if len(targets) < batch {
		return s.completeBroadcastTx(ctx, tx, b)
	}
	if wait > 0 {
		if _, err := tx.Exec(ctx, `UPDATE broadcasts SET next_batch_at = now() + make_interval(secs => $2) WHERE id = $1`, b.ID, wait.Seconds()); err != nil {
			return false, fmt.Errorf("pace broadcast: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit broadcast batch: %w", err)
	}
	return true, nil
}

// pauseBroadcastTx stops fan-out for a reason of herald's own and commits.
func (s *Store) pauseBroadcastTx(ctx context.Context, tx pgx.Tx, b Broadcast, reason string, detail map[string]any) (bool, error) {
	if _, err := tx.Exec(ctx, `UPDATE broadcasts SET status = 'paused', pause_reason = $2, updated_at = now() WHERE id = $1`, b.ID, reason); err != nil {
		return false, fmt.Errorf("pause broadcast: %w", err)
	}
	data := map[string]any{"name": b.Name, "reason": reason}
	for k, v := range detail {
		data[k] = v
	}
	if _, err := insertEventActorTx(ctx, tx, b.ProjectID, "broadcast.paused", "broadcast", b.ID, data, EventActor{}); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit broadcast pause: %w", err)
	}
	return true, nil
}

func (s *Store) completeBroadcastTx(ctx context.Context, tx pgx.Tx, b Broadcast) (bool, error) {
	st, err := s.broadcastStats(ctx, tx, b.ID)
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE broadcasts SET status = 'completed', updated_at = now() WHERE id = $1`, b.ID); err != nil {
		return false, fmt.Errorf("complete broadcast: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, b.ProjectID, "broadcast.completed", "broadcast", b.ID, map[string]any{
		"name": b.Name, "recipients": st.Recipients, "suppressed": st.Suppressed, "failed": st.Failed,
	}, EventActor{}); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit broadcast completion: %w", err)
	}
	return true, nil
}

// FlattenProperties renders contact properties as template variables:
// scalars verbatim in their natural text form, anything else as JSON.
func FlattenProperties(raw json.RawMessage) map[string]string {
	out := map[string]string{}
	if len(raw) == 0 {
		return out
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return out
	}
	for k, v := range m {
		switch v := v.(type) {
		case string:
			out[k] = v
		case bool:
			out[k] = strconv.FormatBool(v)
		case float64:
			out[k] = strconv.FormatFloat(v, 'f', -1, 64)
		case nil:
			out[k] = ""
		default:
			b, _ := json.Marshal(v)
			out[k] = string(b)
		}
	}
	return out
}
