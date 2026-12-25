package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
	"github.com/Dvorinka/herald/internal/render"
)

var (
	ErrSMSTemplateExists         = errors.New("sms template name exists")
	ErrSMSBroadcastNotSendable   = errors.New("sms broadcast cannot be sent")
	ErrSMSBroadcastActive        = errors.New("sms broadcast is sending")
	ErrSMSBroadcastNotCancelable = errors.New("sms broadcast cannot be canceled")
	ErrNoSMSSender               = errors.New("no enabled sms sender")
)

// --- quiet hours and pacing ---

func parseClockMinutes(v string) (int, bool) {
	parts := strings.Split(strings.TrimSpace(v), ":")
	if len(parts) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// ValidQuietHours validates the optional per-sender quiet-hours window.
func ValidQuietHours(cfg SMSConfig) bool {
	start, end := strings.TrimSpace(cfg.QuietHoursStart), strings.TrimSpace(cfg.QuietHoursEnd)
	if start == "" && end == "" {
		return true
	}
	sm, ok1 := parseClockMinutes(start)
	em, ok2 := parseClockMinutes(end)
	if !ok1 || !ok2 || sm == em {
		return false
	}
	if tz := strings.TrimSpace(cfg.QuietHoursTimezone); tz != "" {
		if _, err := time.LoadLocation(tz); err != nil {
			return false
		}
	}
	return true
}

// QuietUntil reports whether now falls in this sender's configured quiet
// hours and, if so, when they end.
func (snd SMSSender) QuietUntil(now time.Time) (bool, time.Time) {
	cfg := ParseSMSConfig(snd.ConfigJSON)
	start, end := strings.TrimSpace(cfg.QuietHoursStart), strings.TrimSpace(cfg.QuietHoursEnd)
	if start == "" || end == "" {
		return false, time.Time{}
	}
	sm, ok1 := parseClockMinutes(start)
	em, ok2 := parseClockMinutes(end)
	if !ok1 || !ok2 || sm == em {
		return false, time.Time{}
	}
	loc := time.UTC
	if tz := strings.TrimSpace(cfg.QuietHoursTimezone); tz != "" {
		if l, err := time.LoadLocation(tz); err == nil {
			loc = l
		}
	}
	local := now.In(loc)
	minute := local.Hour()*60 + local.Minute()
	endToday := time.Date(local.Year(), local.Month(), local.Day(), em/60, em%60, 0, 0, loc)
	if sm < em {
		if minute >= sm && minute < em {
			return true, endToday
		}
		return false, time.Time{}
	}
	if minute >= sm {
		return true, endToday.AddDate(0, 0, 1)
	}
	if minute < em {
		return true, endToday
	}
	return false, time.Time{}
}

// PromoteDueScheduledSMS moves due scheduled messages to queued and emits
// sms.queued for each. Called by the worker before claiming.
func (s *Store) PromoteDueScheduledSMS(ctx context.Context) (int64, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin promote scheduled sms: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `
		SELECT id, project_id, to_number, sender_id FROM sms_messages
		WHERE status = 'scheduled' AND scheduled_at <= now()
		ORDER BY scheduled_at, id LIMIT 200 FOR UPDATE SKIP LOCKED`)
	if err != nil {
		return 0, fmt.Errorf("select due scheduled sms: %w", err)
	}
	type dueRow struct {
		id, projectID, to string
		senderID          *string
	}
	var due []dueRow
	for rows.Next() {
		var r dueRow
		if err := rows.Scan(&r.id, &r.projectID, &r.to, &r.senderID); err != nil {
			rows.Close()
			return 0, err
		}
		due = append(due, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, r := range due {
		if _, err := tx.Exec(ctx, `UPDATE sms_messages SET status = 'queued', next_attempt_at = now(), updated_at = now() WHERE id = $1 AND status = 'scheduled'`, r.id); err != nil {
			return 0, err
		}
		data := map[string]any{"to": r.to, "status": "queued"}
		if r.senderID != nil {
			data["sender_id"] = *r.senderID
		}
		if _, err := insertEventTx(ctx, tx, r.projectID, "sms.queued", "sms_message", r.id, data); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit promote scheduled sms: %w", err)
	}
	return int64(len(due)), nil
}

// DeferSMS returns a claimed message to queued without counting an attempt,
// used when the sender is inside quiet hours.
func (s *Store) DeferSMS(ctx context.Context, messageID string, at time.Time) error {
	_, err := s.db.Exec(ctx, `
		UPDATE sms_messages SET status = 'queued', next_attempt_at = $2, claimed_at = NULL, updated_at = now()
		WHERE id = $1 AND status = 'sending'`, messageID, at)
	if err != nil {
		return fmt.Errorf("defer sms: %w", err)
	}
	return nil
}

// --- SMS templates ---

type SMSTemplate struct {
	ID        string
	ProjectID string
	Name      string
	Version   int
	Body      string
	Variables []string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type SMSTemplateVersion struct {
	TemplateID string
	ProjectID  string
	Version    int
	Body       string
	Variables  []string
	CreatedAt  time.Time
}

const smsTemplateColumns = `t.id, t.project_id, t.name, v.version, v.body, v.variables, t.created_at, t.updated_at`

func scanSMSTemplate(row pgx.Row) (SMSTemplate, error) {
	var t SMSTemplate
	err := row.Scan(&t.ID, &t.ProjectID, &t.Name, &t.Version, &t.Body, &t.Variables, &t.CreatedAt, &t.UpdatedAt)
	if t.Variables == nil {
		t.Variables = []string{}
	}
	return t, err
}

func smsTemplateVars(body string) []string {
	return render.Variables(&body)
}

func (s *Store) CreateSMSTemplate(ctx context.Context, projectID, name, body string, actor EventActor) (SMSTemplate, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SMSTemplate{}, fmt.Errorf("begin create sms template: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	t := SMSTemplate{ID: id.New("smst"), ProjectID: projectID, Name: name, Version: 1, Body: body, Variables: smsTemplateVars(body)}
	if err := tx.QueryRow(ctx, `
		INSERT INTO sms_templates (id, project_id, name, current_version) VALUES ($1,$2,$3,1)
		RETURNING created_at, updated_at`, t.ID, projectID, name).Scan(&t.CreatedAt, &t.UpdatedAt); err != nil {
		if isUniqueViolation(err) {
			return SMSTemplate{}, ErrExists
		}
		return SMSTemplate{}, fmt.Errorf("create sms template: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO sms_template_versions (template_id, project_id, version, body, variables) VALUES ($1,$2,1,$3,$4)`, t.ID, projectID, body, t.Variables); err != nil {
		return SMSTemplate{}, fmt.Errorf("create sms template version: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "sms_template.created", "sms_template", t.ID, map[string]any{"name": name, "version": 1}, actor); err != nil {
		return SMSTemplate{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SMSTemplate{}, fmt.Errorf("commit create sms template: %w", err)
	}
	return t, nil
}

func (s *Store) GetSMSTemplate(ctx context.Context, projectID, templateID string) (SMSTemplate, error) {
	t, err := scanSMSTemplate(s.db.QueryRow(ctx, `SELECT `+smsTemplateColumns+`
		FROM sms_templates t JOIN sms_template_versions v ON v.template_id = t.id AND v.version = t.current_version
		WHERE t.project_id = $1 AND t.id = $2`, projectID, templateID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SMSTemplate{}, ErrNotFound
	}
	return t, err
}

func (s *Store) ListSMSTemplates(ctx context.Context, projectID string) ([]SMSTemplate, error) {
	rows, err := s.db.Query(ctx, `SELECT `+smsTemplateColumns+`
		FROM sms_templates t JOIN sms_template_versions v ON v.template_id = t.id AND v.version = t.current_version
		WHERE t.project_id = $1 ORDER BY t.created_at DESC, t.id DESC`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list sms templates: %w", err)
	}
	defer rows.Close()
	var out []SMSTemplate
	for rows.Next() {
		t, err := scanSMSTemplate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) GetSMSTemplateVersion(ctx context.Context, projectID, templateID string, version int) (SMSTemplateVersion, error) {
	var v SMSTemplateVersion
	err := s.db.QueryRow(ctx, `SELECT template_id, project_id, version, body, variables, created_at
		FROM sms_template_versions WHERE project_id = $1 AND template_id = $2 AND version = $3`, projectID, templateID, version).
		Scan(&v.TemplateID, &v.ProjectID, &v.Version, &v.Body, &v.Variables, &v.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return SMSTemplateVersion{}, ErrNotFound
	}
	if v.Variables == nil {
		v.Variables = []string{}
	}
	return v, err
}

func (s *Store) ListSMSTemplateVersions(ctx context.Context, projectID, templateID string) ([]SMSTemplateVersion, error) {
	var exists bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sms_templates WHERE project_id = $1 AND id = $2)`, projectID, templateID).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	rows, err := s.db.Query(ctx, `SELECT template_id, project_id, version, body, variables, created_at
		FROM sms_template_versions WHERE project_id = $1 AND template_id = $2 ORDER BY version DESC`, projectID, templateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SMSTemplateVersion
	for rows.Next() {
		var v SMSTemplateVersion
		if err := rows.Scan(&v.TemplateID, &v.ProjectID, &v.Version, &v.Body, &v.Variables, &v.CreatedAt); err != nil {
			return nil, err
		}
		if v.Variables == nil {
			v.Variables = []string{}
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// UpdateSMSTemplate updates the name and/or creates a new version when the
// body changes.
func (s *Store) UpdateSMSTemplate(ctx context.Context, projectID, templateID string, name, body *string, actor EventActor) (SMSTemplate, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SMSTemplate{}, fmt.Errorf("begin update sms template: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var curName string
	var curVersion int
	if err := tx.QueryRow(ctx, `SELECT name, current_version FROM sms_templates WHERE project_id = $1 AND id = $2 FOR UPDATE`, projectID, templateID).Scan(&curName, &curVersion); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SMSTemplate{}, ErrNotFound
		}
		return SMSTemplate{}, err
	}
	newName := curName
	if name != nil && *name != curName {
		if _, err := tx.Exec(ctx, `UPDATE sms_templates SET name = $3, updated_at = now() WHERE project_id = $1 AND id = $2`, projectID, templateID, *name); err != nil {
			if isUniqueViolation(err) {
				return SMSTemplate{}, ErrExists
			}
			return SMSTemplate{}, err
		}
		newName = *name
	}
	if body != nil {
		var curBody string
		if err := tx.QueryRow(ctx, `SELECT body FROM sms_template_versions WHERE template_id = $1 AND version = $2`, templateID, curVersion).Scan(&curBody); err != nil {
			return SMSTemplate{}, err
		}
		if *body != curBody {
			curVersion++
			if _, err := tx.Exec(ctx, `INSERT INTO sms_template_versions (template_id, project_id, version, body, variables) VALUES ($1,$2,$3,$4,$5)`, templateID, projectID, curVersion, *body, smsTemplateVars(*body)); err != nil {
				return SMSTemplate{}, err
			}
			if _, err := tx.Exec(ctx, `UPDATE sms_templates SET current_version = $3, updated_at = now() WHERE project_id = $1 AND id = $2`, projectID, templateID, curVersion); err != nil {
				return SMSTemplate{}, err
			}
		}
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "sms_template.updated", "sms_template", templateID, map[string]any{"name": newName, "version": curVersion}, actor); err != nil {
		return SMSTemplate{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SMSTemplate{}, err
	}
	return s.GetSMSTemplate(ctx, projectID, templateID)
}

func (s *Store) DeleteSMSTemplate(ctx context.Context, projectID, templateID string, actor EventActor) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `DELETE FROM sms_templates WHERE project_id = $1 AND id = $2`, projectID, templateID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "sms_template.deleted", "sms_template", templateID, map[string]any{}, actor); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// --- SMS broadcasts ---

type SMSBroadcast struct {
	ID              string
	ProjectID       string
	Name            string
	Body            string
	TemplateID      *string
	TemplateVersion *int
	Variables       json.RawMessage
	SenderID        *string
	Status          string
	ScheduledAt     *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
	Counts          SMSBroadcastCounts
}

type SMSBroadcastCounts struct {
	Total      int `json:"total"`
	Pending    int `json:"pending"`
	Queued     int `json:"queued"`
	Suppressed int `json:"suppressed"`
	Failed     int `json:"failed"`
	Canceled   int `json:"canceled"`
}

type SMSBroadcastRecipient struct {
	ToNumber     string  `json:"to"`
	Status       string  `json:"status"`
	SMSMessageID *string `json:"sms_message_id"`
	Detail       string  `json:"detail"`
}

const smsBroadcastColumns = `id, project_id, name, body, template_id, template_version, variables, sender_id, status, scheduled_at, created_at, updated_at`

func scanSMSBroadcast(row pgx.Row) (SMSBroadcast, error) {
	var b SMSBroadcast
	err := row.Scan(&b.ID, &b.ProjectID, &b.Name, &b.Body, &b.TemplateID, &b.TemplateVersion, &b.Variables, &b.SenderID, &b.Status, &b.ScheduledAt, &b.CreatedAt, &b.UpdatedAt)
	if b.Variables == nil {
		b.Variables = json.RawMessage("{}")
	}
	return b, err
}

func (s *Store) smsBroadcastCounts(ctx context.Context, id string) (SMSBroadcastCounts, error) {
	var c SMSBroadcastCounts
	err := s.db.QueryRow(ctx, `SELECT count(*),
		count(*) FILTER (WHERE status = 'pending'),
		count(*) FILTER (WHERE status = 'queued'),
		count(*) FILTER (WHERE status = 'suppressed'),
		count(*) FILTER (WHERE status = 'failed'),
		count(*) FILTER (WHERE status = 'canceled')
		FROM sms_broadcast_recipients WHERE broadcast_id = $1`, id).Scan(&c.Total, &c.Pending, &c.Queued, &c.Suppressed, &c.Failed, &c.Canceled)
	return c, err
}

func (s *Store) CreateSMSBroadcast(ctx context.Context, projectID, name, body string, templateID *string, templateVersion *int, variables json.RawMessage, senderID *string, recipients []string, scheduledAt *time.Time, actor EventActor) (SMSBroadcast, error) {
	if len(variables) == 0 {
		variables = json.RawMessage("{}")
	}
	status := "draft"
	if scheduledAt != nil {
		status = "scheduled"
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SMSBroadcast{}, fmt.Errorf("begin create sms broadcast: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	b := SMSBroadcast{ID: id.New("smsbc"), ProjectID: projectID, Name: name, Body: body, TemplateID: templateID, TemplateVersion: templateVersion, Variables: variables, SenderID: senderID, Status: status, ScheduledAt: scheduledAt}
	if err := tx.QueryRow(ctx, `
		INSERT INTO sms_broadcasts (id, project_id, name, body, template_id, template_version, variables, sender_id, status, scheduled_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		RETURNING created_at, updated_at`, b.ID, projectID, name, body, templateID, templateVersion, string(variables), senderID, status, scheduledAt).Scan(&b.CreatedAt, &b.UpdatedAt); err != nil {
		return SMSBroadcast{}, fmt.Errorf("create sms broadcast: %w", err)
	}
	for _, to := range recipients {
		if _, err := tx.Exec(ctx, `INSERT INTO sms_broadcast_recipients (broadcast_id, to_number) VALUES ($1,$2) ON CONFLICT DO NOTHING`, b.ID, to); err != nil {
			return SMSBroadcast{}, err
		}
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "sms_broadcast.created", "sms_broadcast", b.ID, map[string]any{"name": name, "recipients": len(recipients), "status": status}, actor); err != nil {
		return SMSBroadcast{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SMSBroadcast{}, err
	}
	b.Counts, _ = s.smsBroadcastCounts(ctx, b.ID)
	return b, nil
}

func (s *Store) GetSMSBroadcast(ctx context.Context, projectID, broadcastID string) (SMSBroadcast, error) {
	b, err := scanSMSBroadcast(s.db.QueryRow(ctx, `SELECT `+smsBroadcastColumns+` FROM sms_broadcasts WHERE project_id = $1 AND id = $2`, projectID, broadcastID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SMSBroadcast{}, ErrNotFound
	}
	if err != nil {
		return SMSBroadcast{}, err
	}
	b.Counts, err = s.smsBroadcastCounts(ctx, b.ID)
	return b, err
}

func (s *Store) ListSMSBroadcasts(ctx context.Context, projectID string) ([]SMSBroadcast, error) {
	rows, err := s.db.Query(ctx, `SELECT `+smsBroadcastColumns+` FROM sms_broadcasts WHERE project_id = $1 ORDER BY created_at DESC, id DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SMSBroadcast
	for rows.Next() {
		b, err := scanSMSBroadcast(rows)
		if err != nil {
			return nil, err
		}
		b.Counts, _ = s.smsBroadcastCounts(ctx, b.ID)
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) ListSMSBroadcastRecipients(ctx context.Context, broadcastID string) ([]SMSBroadcastRecipient, error) {
	rows, err := s.db.Query(ctx, `SELECT to_number, status, sms_message_id, detail FROM sms_broadcast_recipients WHERE broadcast_id = $1 ORDER BY to_number`, broadcastID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SMSBroadcastRecipient
	for rows.Next() {
		var r SMSBroadcastRecipient
		if err := rows.Scan(&r.ToNumber, &r.Status, &r.SMSMessageID, &r.Detail); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) DeleteSMSBroadcast(ctx context.Context, projectID, broadcastID string, actor EventActor) error {
	b, err := s.GetSMSBroadcast(ctx, projectID, broadcastID)
	if errors.Is(err, ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if b.Status == "sending" {
		return ErrSMSBroadcastActive
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM sms_broadcasts WHERE project_id = $1 AND id = $2`, projectID, broadcastID); err != nil {
		return err
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "sms_broadcast.deleted", "sms_broadcast", broadcastID, map[string]any{}, actor); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SendSMSBroadcast turns a draft or scheduled broadcast's recipients into
// queued/suppressed sms_messages in one transaction, checking SMS
// suppression before every queue and preserving body/template attribution.
func (s *Store) SendSMSBroadcast(ctx context.Context, projectID, broadcastID string, actor EventActor) (SMSBroadcast, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SMSBroadcast{}, fmt.Errorf("begin send sms broadcast: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	b, err := scanSMSBroadcast(tx.QueryRow(ctx, `SELECT `+smsBroadcastColumns+` FROM sms_broadcasts WHERE project_id = $1 AND id = $2 FOR UPDATE`, projectID, broadcastID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SMSBroadcast{}, ErrNotFound
	}
	if err != nil {
		return SMSBroadcast{}, err
	}
	if b.Status != "draft" && b.Status != "scheduled" {
		return SMSBroadcast{}, ErrSMSBroadcastNotSendable
	}
	senderID := b.SenderID
	if senderID == nil {
		var sid string
		err := tx.QueryRow(ctx, `SELECT id FROM sms_senders WHERE project_id = $1 AND enabled AND kind <> 'android' ORDER BY created_at, id LIMIT 1`, projectID).Scan(&sid)
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, `SELECT id FROM sms_senders WHERE project_id = $1 AND enabled ORDER BY created_at, id LIMIT 1`, projectID).Scan(&sid)
		}
		if err == nil {
			senderID = &sid
		}
	}
	rows, err := tx.Query(ctx, `SELECT to_number FROM sms_broadcast_recipients WHERE broadcast_id = $1 ORDER BY to_number FOR UPDATE`, broadcastID)
	if err != nil {
		return SMSBroadcast{}, err
	}
	var recipients []string
	for rows.Next() {
		var to string
		if err := rows.Scan(&to); err != nil {
			rows.Close()
			return SMSBroadcast{}, err
		}
		recipients = append(recipients, to)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return SMSBroadcast{}, err
	}
	supRows, err := tx.Query(ctx, `SELECT lower(address) FROM suppressions WHERE project_id = $1 AND type = 'sms' AND address IS NOT NULL`, projectID)
	if err != nil {
		return SMSBroadcast{}, err
	}
	suppressed := map[string]bool{}
	for supRows.Next() {
		var addr string
		if err := supRows.Scan(&addr); err != nil {
			supRows.Close()
			return SMSBroadcast{}, err
		}
		suppressed[addr] = true
	}
	supRows.Close()
	if err := supRows.Err(); err != nil {
		return SMSBroadcast{}, err
	}
	queuedNeeded := false
	for _, to := range recipients {
		if !suppressed[strings.ToLower(to)] {
			queuedNeeded = true
			break
		}
	}
	if queuedNeeded && senderID == nil {
		return SMSBroadcast{}, ErrNoSMSSender
	}
	meta, _ := json.Marshal(map[string]any{"broadcast_id": b.ID})
	now := time.Now()
	for _, to := range recipients {
		status := "queued"
		typ := "sms.queued"
		isSup := suppressed[strings.ToLower(to)]
		if isSup {
			status = "suppressed"
			typ = "sms.suppressed"
		}
		mid := id.New("sms")
		var sndArg any
		if senderID != nil && !isSup {
			sndArg = *senderID
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO sms_messages (id, project_id, sender_id, to_number, body, media_urls, status, next_attempt_at,
				metadata, created_at, updated_at, template_id, template_version, variables, broadcast_id)
			VALUES ($1,$2,$3,$4,$5,'{}',$6,$7,$8,$9,$9,$10,$11,$12,$13)`,
			mid, projectID, sndArg, to, b.Body, status, now, string(meta), now, b.TemplateID, b.TemplateVersion, string(b.Variables), b.ID); err != nil {
			return SMSBroadcast{}, fmt.Errorf("insert broadcast sms: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE sms_broadcast_recipients SET status = $3, sms_message_id = $4, detail = $5 WHERE broadcast_id = $1 AND to_number = $2`,
			b.ID, to, status, mid, func() string {
				if isSup {
					return "suppressed before handoff"
				}
				return ""
			}()); err != nil {
			return SMSBroadcast{}, err
		}
		data := map[string]any{"to": to, "status": status, "broadcast_id": b.ID}
		if senderID != nil && !isSup {
			data["sender_id"] = *senderID
		}
		if _, err := insertEventActorTx(ctx, tx, projectID, typ, "sms_message", mid, data, actor); err != nil {
			return SMSBroadcast{}, err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE sms_broadcasts SET status = 'sending', updated_at = now() WHERE id = $1`, b.ID); err != nil {
		return SMSBroadcast{}, err
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "sms_broadcast.sent", "sms_broadcast", b.ID, map[string]any{"recipients": len(recipients)}, actor); err != nil {
		return SMSBroadcast{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SMSBroadcast{}, err
	}
	return s.GetSMSBroadcast(ctx, projectID, broadcastID)
}

func (s *Store) CancelSMSBroadcast(ctx context.Context, projectID, broadcastID string, actor EventActor) (SMSBroadcast, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SMSBroadcast{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	b, err := scanSMSBroadcast(tx.QueryRow(ctx, `SELECT `+smsBroadcastColumns+` FROM sms_broadcasts WHERE project_id = $1 AND id = $2 FOR UPDATE`, projectID, broadcastID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SMSBroadcast{}, ErrNotFound
	}
	if err != nil {
		return SMSBroadcast{}, err
	}
	if b.Status != "draft" && b.Status != "scheduled" {
		return SMSBroadcast{}, ErrSMSBroadcastNotCancelable
	}
	if _, err := tx.Exec(ctx, `UPDATE sms_broadcasts SET status = 'canceled', updated_at = now() WHERE id = $1`, b.ID); err != nil {
		return SMSBroadcast{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE sms_broadcast_recipients SET status = 'canceled', detail = 'broadcast canceled' WHERE broadcast_id = $1 AND status = 'pending'`, b.ID); err != nil {
		return SMSBroadcast{}, err
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "sms_broadcast.canceled", "sms_broadcast", b.ID, map[string]any{}, actor); err != nil {
		return SMSBroadcast{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SMSBroadcast{}, err
	}
	return s.GetSMSBroadcast(ctx, projectID, broadcastID)
}

// QueueDueSMSBroadcasts sends scheduled broadcasts whose time has arrived.
func (s *Store) QueueDueSMSBroadcasts(ctx context.Context) (int, error) {
	rows, err := s.db.Query(ctx, `SELECT project_id, id FROM sms_broadcasts WHERE status = 'scheduled' AND scheduled_at <= now() ORDER BY scheduled_at, id LIMIT 20`)
	if err != nil {
		return 0, err
	}
	type pair struct{ projectID, id string }
	var due []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.projectID, &p.id); err != nil {
			rows.Close()
			return 0, err
		}
		due = append(due, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, p := range due {
		if _, err := s.SendSMSBroadcast(ctx, p.projectID, p.id, EventActor{}); err != nil {
			return 0, err
		}
	}
	return len(due), nil
}
