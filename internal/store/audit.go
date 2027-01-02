package store

import (
	"bytes"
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

// AuditFilter narrows the audit log read. Types restricts to the audit
// catalog (see the API layer); within it, Type keeps the ListEvents
// shape: "prefix.*" matches every type under the prefix, anything else
// matches exactly. ActorType is "user" or "api_key" (empty: either);
// ActorID matches that kind's id column, or either column when
// ActorType is empty. From/To bound created_at, From inclusive and To
// inclusive; the zero time leaves that side open.
type AuditFilter struct {
	Type      string
	ActorType string
	ActorID   string
	From      time.Time
	To        time.Time
}

// AuditTypes is the closed catalog of admin-action event types the
// audit log carries. The API layer validates ?type= against it; the
// store query restricts to it so operational events (email.*, inbound.*
// and friends) never leak into the audit read. member.* rows predating
// actor capture stay listed: they are admin actions too, with a null
// actor.
var AuditTypes = []string{
	"apikey.created", "apikey.revoked",
	"member.invited", "member.invite_revoked", "member.joined", "member.role_changed", "member.removed",
	"project.created", "project.updated",
	"domain.created", "domain.updated", "domain.deleted", "domain.provider_changed",
	"inbound_source.created", "inbound_source.updated", "inbound_source.deleted", "inbound_source.token_rotated",
	"webhook_endpoint.created", "webhook_endpoint.updated", "webhook_endpoint.deleted", "webhook_endpoint.secret_rotated",
	"provider.created", "provider.updated", "provider.deleted",
	"sms_sender.created", "sms_sender.updated", "sms_sender.deleted", "sms_sender.token_rotated",
	"sms.canceled",
	"push_subscription.created", "push_subscription.updated", "push_subscription.deleted",
	"push_sender.created", "push_sender.updated", "push_sender.deleted",
	"push.canceled",
	"voice_sender.created", "voice_sender.updated", "voice_sender.deleted",
	"settings.retention_changed", "settings.tracking_changed", "settings.rate_limits_changed", "settings.alert_thresholds_changed", "settings.campaigns_changed", "settings.usage_limits_changed", "settings.security_changed", "settings.instance_updated", "settings.instance_unset",
	"agent.write",
}

// RecordAgentWrite appends an agent.write audit event for one mutating
// CLI/MCP API call. The actor is the authenticated token identity (or the
// signed-in user for a session-driven call), so operators can see exactly
// which key an agent used, from where, and which request it made. Fan-out is
// suppressed: audit records are not webhook payloads.
func (s *Store) RecordAgentWrite(ctx context.Context, projectID string, actor EventActor, client, method, path string, status int) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	subjectType, subjectID := "api_key", actor.APIKeyID
	if subjectID == "" {
		subjectType, subjectID = "project", projectID
	}
	data := map[string]any{
		"client": client,
		"method": method,
		"path":   path,
		"status": status,
	}
	if _, err := insertEventRoutedTx(ctx, tx, projectID, "agent.write", subjectType, subjectID, data, actor, "", true); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ListAuditEvents pages the project's audit events newest first, cursor
// by event id compared on seq like ListEvents. A cursor id the project
// does not know is ErrInvalidCursor.
func (s *Store) ListAuditEvents(ctx context.Context, projectID string, f AuditFilter, cursor string, limit int) ([]Event, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{projectID, AuditTypes}
	where := "e.project_id = $1 AND e.type = ANY($2::text[])"
	if f.Type != "" {
		if strings.HasSuffix(f.Type, ".*") {
			args = append(args, strings.TrimSuffix(f.Type, "*"))
			where += fmt.Sprintf(" AND starts_with(e.type, $%d)", len(args))
		} else {
			args = append(args, f.Type)
			where += fmt.Sprintf(" AND e.type = $%d", len(args))
		}
	}
	switch f.ActorType {
	case "user":
		where += " AND e.actor_user_id IS NOT NULL"
	case "api_key":
		where += " AND e.actor_api_key_id IS NOT NULL"
	}
	if f.ActorID != "" {
		args = append(args, f.ActorID)
		switch f.ActorType {
		case "user":
			where += fmt.Sprintf(" AND e.actor_user_id = $%d", len(args))
		case "api_key":
			where += fmt.Sprintf(" AND e.actor_api_key_id = $%d", len(args))
		default:
			where += fmt.Sprintf(" AND (e.actor_user_id = $%d OR e.actor_api_key_id = $%d)", len(args), len(args))
		}
	}
	if !f.From.IsZero() {
		args = append(args, f.From)
		where += fmt.Sprintf(" AND e.created_at >= $%d", len(args))
	}
	if !f.To.IsZero() {
		args = append(args, f.To)
		where += fmt.Sprintf(" AND e.created_at <= $%d", len(args))
	}
	if cursor != "" {
		var seq int64
		err := s.db.QueryRow(ctx, `SELECT seq FROM events WHERE project_id = $1 AND id = $2`, projectID, cursor).Scan(&seq)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, "", ErrInvalidCursor
		}
		if err != nil {
			return nil, "", err
		}
		args = append(args, seq)
		where += fmt.Sprintf(" AND e.seq < $%d", len(args))
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(ctx, `
		SELECT `+eventColumns+`
		`+eventJoins+` WHERE `+where+`
		ORDER BY e.seq DESC LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, "", fmt.Errorf("list audit events: %w", err)
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, "", fmt.Errorf("scan audit event: %w", err)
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

// ---------------------------------------------------------------------------
// Durable hash-chained audit records (audit_records). Unlike the event-log
// audit read above, these rows have no cascading FKs: they survive project
// and organization deletion, and each record's SHA-256 covers the previous
// record's hash, so alteration, deletion or reordering breaks verification.

const auditChainLockKey = "herald.audit_chain"

// AuditRecord is one row of the durable chain.
type AuditRecord struct {
	Seq            int64
	ID             string
	OrganizationID *string
	ProjectID      *string
	ActorType      string
	ActorID        string
	ActorName      string
	ActorIP        string
	Action         string
	ResourceType   string
	ResourceID     string
	Details        json.RawMessage
	PrevHash       []byte
	RecordHash     []byte
	CreatedAt      time.Time
}

// AuditRecordInput is what a caller appends; ID, Seq, hashes and (when
// zero) CreatedAt are filled in by the store.
type AuditRecordInput struct {
	OrganizationID *string
	ProjectID      *string
	ActorType      string
	ActorID        string
	ActorName      string
	ActorIP        string
	Action         string
	ResourceType   string
	ResourceID     string
	Details        json.RawMessage
	CreatedAt      time.Time
}

const auditRecordColumns = `seq, id, organization_id, project_id, actor_type, actor_id, actor_name, actor_ip, action, resource_type, resource_id, details, prev_hash, record_hash, created_at`

func scanAuditRecord(row pgx.Row) (AuditRecord, error) {
	var r AuditRecord
	err := row.Scan(&r.Seq, &r.ID, &r.OrganizationID, &r.ProjectID, &r.ActorType, &r.ActorID, &r.ActorName, &r.ActorIP, &r.Action, &r.ResourceType, &r.ResourceID, &r.Details, &r.PrevHash, &r.RecordHash, &r.CreatedAt)
	if err == nil && len(r.Details) == 0 {
		r.Details = json.RawMessage("{}")
	}
	return r, err
}

func genesisHash() []byte { return make([]byte, sha256.Size) }

// canonicalDetails normalizes a JSONB document to the exact bytes the
// chain hash covers: decoded with UseNumber (number literals survive)
// and re-marshaled with sorted object keys, so Postgres's own jsonb
// normalization on read-back cannot change the hashed form.
func canonicalDetails(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("audit details: %w", err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("audit details: %w", err)
	}
	return out, nil
}

func auditRecordHash(r AuditRecord) ([]byte, error) {
	details, err := canonicalDetails(r.Details)
	if err != nil {
		return nil, err
	}
	// Canonical struct covering EVERY exported field except record_hash:
	// JSON encoding gives unambiguous field boundaries (a byte shifted
	// across an adjacent field changes the marshaled form).
	canonical := struct {
		Seq            int64           `json:"seq"`
		ID             string          `json:"id"`
		OrganizationID *string         `json:"organization_id"`
		ProjectID      *string         `json:"project_id"`
		ActorType      string          `json:"actor_type"`
		ActorID        string          `json:"actor_id"`
		ActorName      string          `json:"actor_name"`
		ActorIP        string          `json:"actor_ip"`
		Action         string          `json:"action"`
		ResourceType   string          `json:"resource_type"`
		ResourceID     string          `json:"resource_id"`
		Details        json.RawMessage `json:"details"`
		PrevHash       string          `json:"prev_hash"`
		CreatedAt      string          `json:"created_at"`
	}{
		Seq:            r.Seq,
		ID:             r.ID,
		OrganizationID: r.OrganizationID,
		ProjectID:      r.ProjectID,
		ActorType:      r.ActorType,
		ActorID:        r.ActorID,
		ActorName:      r.ActorName,
		ActorIP:        r.ActorIP,
		Action:         r.Action,
		ResourceType:   r.ResourceType,
		ResourceID:     r.ResourceID,
		Details:        details,
		PrevHash:       hex.EncodeToString(r.PrevHash),
		CreatedAt:      r.CreatedAt.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano),
	}
	raw, err := json.Marshal(canonical)
	if err != nil {
		return nil, fmt.Errorf("audit record hash: %w", err)
	}
	sum := sha256.Sum256(raw)
	return sum[:], nil
}

func appendAuditTx(ctx context.Context, q pgx.Tx, in AuditRecordInput) (AuditRecord, error) {
	if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, auditChainLockKey); err != nil {
		return AuditRecord{}, fmt.Errorf("lock audit chain: %w", err)
	}
	var prev []byte
	err := q.QueryRow(ctx, `SELECT record_hash FROM audit_records ORDER BY seq DESC LIMIT 1`).Scan(&prev)
	if errors.Is(err, pgx.ErrNoRows) {
		prev = genesisHash()
	} else if err != nil {
		return AuditRecord{}, fmt.Errorf("read audit chain head: %w", err)
	}
	details, err := canonicalDetails(in.Details)
	if err != nil {
		return AuditRecord{}, err
	}
	rec := AuditRecord{
		ID: id.New("aud"), OrganizationID: in.OrganizationID, ProjectID: in.ProjectID,
		ActorType: in.ActorType, ActorID: in.ActorID, ActorName: in.ActorName, ActorIP: in.ActorIP,
		Action: in.Action, ResourceType: in.ResourceType, ResourceID: in.ResourceID,
		Details: details, PrevHash: prev, CreatedAt: in.CreatedAt,
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now()
	}
	rec.CreatedAt = rec.CreatedAt.UTC().Truncate(time.Microsecond)
	// Pre-allocate seq so the hash covers it: the record hash commits to
	// its position in the chain, not just to insertion order.
	if err := q.QueryRow(ctx, `SELECT nextval(pg_get_serial_sequence('audit_records', 'seq'))`).Scan(&rec.Seq); err != nil {
		return AuditRecord{}, fmt.Errorf("allocate audit seq: %w", err)
	}
	rec.RecordHash, err = auditRecordHash(rec)
	if err != nil {
		return AuditRecord{}, err
	}
	if _, err := q.Exec(ctx, `
		INSERT INTO audit_records (seq, id, organization_id, project_id, actor_type, actor_id, actor_name, actor_ip, action, resource_type, resource_id, details, prev_hash, record_hash, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`, rec.Seq, rec.ID, rec.OrganizationID, rec.ProjectID, rec.ActorType, rec.ActorID, rec.ActorName, rec.ActorIP, rec.Action, rec.ResourceType, rec.ResourceID, details, rec.PrevHash, rec.RecordHash, rec.CreatedAt); err != nil {
		return AuditRecord{}, fmt.Errorf("append audit record: %w", err)
	}
	return rec, nil
}

// AppendAuditRecord appends one record to the durable chain in its own
// transaction, serialized against concurrent appends by an advisory lock.
func (s *Store) AppendAuditRecord(ctx context.Context, in AuditRecordInput) (AuditRecord, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return AuditRecord{}, fmt.Errorf("begin audit append: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rec, err := AppendAuditRecordTx(ctx, tx, in)
	if err != nil {
		return AuditRecord{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return AuditRecord{}, fmt.Errorf("commit audit append: %w", err)
	}
	return rec, nil
}

// AppendAuditRecordTx appends within the caller's transaction (same
// advisory-lock serialization). The caller owns commit/rollback.
func AppendAuditRecordTx(ctx context.Context, tx pgx.Tx, in AuditRecordInput) (AuditRecord, error) {
	return appendAuditTx(ctx, tx, in)
}

// VerifyAuditChain walks the whole chain oldest-first, checking every
// prev_hash link (genesis = 32 zero bytes) and recomputing each
// record_hash. Any altered field, missing middle row, or reordering
// fails with the offending seq. Returns the number of records checked.
func (s *Store) VerifyAuditChain(ctx context.Context) (int, error) {
	rows, err := s.db.Query(ctx, `SELECT `+auditRecordColumns+` FROM audit_records ORDER BY seq ASC`)
	if err != nil {
		return 0, fmt.Errorf("verify audit chain: %w", err)
	}
	defer rows.Close()
	prev := genesisHash()
	count := 0
	var lastSeq int64
	for rows.Next() {
		rec, err := scanAuditRecord(rows)
		if err != nil {
			return count, fmt.Errorf("verify audit chain: scan: %w", err)
		}
		if rec.Seq <= lastSeq {
			return count, fmt.Errorf("verify audit chain: seq %d out of order after %d", rec.Seq, lastSeq)
		}
		lastSeq = rec.Seq
		if !bytes.Equal(rec.PrevHash, prev) {
			return count, fmt.Errorf("verify audit chain: record seq %d (%s) prev_hash does not link to its predecessor", rec.Seq, rec.ID)
		}
		want, err := auditRecordHash(rec)
		if err != nil {
			return count, err
		}
		if !bytes.Equal(rec.RecordHash, want) {
			return count, fmt.Errorf("verify audit chain: record seq %d (%s) hash mismatch (altered record)", rec.Seq, rec.ID)
		}
		prev = rec.RecordHash
		count++
	}
	if err := rows.Err(); err != nil {
		return count, fmt.Errorf("verify audit chain: %w", err)
	}
	return count, nil
}

// AuditRecordFilter narrows a ListAuditRecords read. ProjectID scopes
// strictly; Action matches exactly; From/To bound created_at (From
// inclusive, To inclusive; zero leaves a side open). Cursor is the seq
// of the last row of the previous page (decimal), "" for the first page.
type AuditRecordFilter struct {
	ProjectID      string
	OrganizationID string
	Action         string
	From           time.Time
	To             time.Time
	Cursor         string
	Limit          int
}

// ListAuditRecords pages the durable chain oldest-first (seq ascending —
// chain order, so an export reads genesis-to-head), scoped strictly by
// project (and organization when given).
func (s *Store) ListAuditRecords(ctx context.Context, f AuditRecordFilter) ([]AuditRecord, string, error) {
	return s.listAuditRecords(ctx, f, false)
}

// ListInstanceAuditRecords pages the whole durable chain oldest-first.
// ProjectID is optional: "" returns every record, including
// instance-scoped rows (project_id IS NULL, e.g. oidc.login) and rows
// whose project was deleted (project.deleted). The cursor is checked
// against the active filters across audit_records.
func (s *Store) ListInstanceAuditRecords(ctx context.Context, f AuditRecordFilter) ([]AuditRecord, string, error) {
	return s.listAuditRecords(ctx, f, true)
}

func (s *Store) listAuditRecords(ctx context.Context, f AuditRecordFilter, instance bool) ([]AuditRecord, string, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	where := "1 = 1"
	var args []any
	if !instance || f.ProjectID != "" {
		args = append(args, f.ProjectID)
		where += fmt.Sprintf(" AND project_id = $%d", len(args))
	}
	if f.OrganizationID != "" {
		args = append(args, f.OrganizationID)
		where += fmt.Sprintf(" AND organization_id = $%d", len(args))
	}
	if f.Action != "" {
		args = append(args, f.Action)
		where += fmt.Sprintf(" AND action = $%d", len(args))
	}
	if !f.From.IsZero() {
		args = append(args, f.From)
		where += fmt.Sprintf(" AND created_at >= $%d", len(args))
	}
	if !f.To.IsZero() {
		args = append(args, f.To)
		where += fmt.Sprintf(" AND created_at <= $%d", len(args))
	}
	if f.Cursor != "" {
		seq, err := strconv.ParseInt(f.Cursor, 10, 64)
		if err != nil || seq <= 0 {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, seq)
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM audit_records WHERE `+where+fmt.Sprintf(` AND seq = $%d)`, len(args)), args...).Scan(&exists); err != nil {
			return nil, "", err
		}
		if !exists {
			return nil, "", ErrInvalidCursor
		}
		where += fmt.Sprintf(" AND seq > $%d", len(args))
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(ctx, `SELECT `+auditRecordColumns+` FROM audit_records WHERE `+where+`
		ORDER BY seq ASC LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, "", fmt.Errorf("list audit records: %w", err)
	}
	defer rows.Close()
	out := []AuditRecord{}
	for rows.Next() {
		rec, err := scanAuditRecord(rows)
		if err != nil {
			return nil, "", fmt.Errorf("scan audit record: %w", err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		next = strconv.FormatInt(out[limit-1].Seq, 10)
		out = out[:limit]
	}
	return out, next, nil
}

// AuditChainHead returns the latest durable audit record and total chain
// count. When the chain is empty it returns Seq 0, RecordHash = genesis (32
// zero bytes), and count 0.
func (s *Store) AuditChainHead(ctx context.Context) (AuditRecord, int64, error) {
	var count int64
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM audit_records`).Scan(&count); err != nil {
		return AuditRecord{}, 0, fmt.Errorf("count audit records: %w", err)
	}
	if count == 0 {
		return AuditRecord{RecordHash: genesisHash()}, 0, nil
	}
	rec, err := scanAuditRecord(s.db.QueryRow(ctx, `SELECT `+auditRecordColumns+` FROM audit_records ORDER BY seq DESC LIMIT 1`))
	if err != nil {
		return AuditRecord{}, count, fmt.Errorf("read audit chain head: %w", err)
	}
	return rec, count, nil
}

// HashHex renders a chain hash for API/export output.
func HashHex(b []byte) string { return hex.EncodeToString(b) }
