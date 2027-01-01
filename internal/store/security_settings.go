package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// SecuritySettings reports non-secret project security policy flags.
type SecuritySettings struct {
	RequireTOTP                  bool  `json:"require_totp"`
	EncryptBodiesAtRest          bool  `json:"encrypt_bodies_at_rest"`
	InstanceEncryptBodiesAtRest  bool  `json:"instance_encrypt_bodies_at_rest"`
	SIEMEnabled                  bool  `json:"siem_enabled"`
	SIEMWebhookSet               bool  `json:"siem_webhook_set"`
	SIEMLastSeq                  int64 `json:"siem_last_seq"`
}

// SecuritySettingsUpdate applies a partial update to a project's security
// policy. When ClearSIEMURL is true, siem_webhook_url_encrypted is nulled.
// When SIEMWebhookURLEnc is non-empty, it replaces the sealed destination.
type SecuritySettingsUpdate struct {
	RequireTOTP         *bool
	EncryptBodiesAtRest *bool
	SIEMEnabled         *bool
	ClearSIEMURL        bool
	SIEMWebhookURLEnc   []byte
}

// SIEMProjectTarget is one project with SIEM audit forwarding enabled.
type SIEMProjectTarget struct {
	ProjectID        string
	WebhookURLEnc    []byte
	LastSeq          int64
}

// GetSecuritySettings reads a project's security policy without exposing the
// sealed SIEM webhook URL.
func (s *Store) GetSecuritySettings(ctx context.Context, projectID string) (SecuritySettings, error) {
	var out SecuritySettings
	err := s.db.QueryRow(ctx, `
		SELECT require_totp, encrypt_bodies_at_rest, siem_enabled,
		       (siem_webhook_url_encrypted IS NOT NULL AND octet_length(siem_webhook_url_encrypted) > 0),
		       siem_last_seq
		FROM projects WHERE id = $1`, projectID,
	).Scan(&out.RequireTOTP, &out.EncryptBodiesAtRest, &out.SIEMEnabled, &out.SIEMWebhookSet, &out.SIEMLastSeq)
	if errors.Is(err, pgx.ErrNoRows) {
		return SecuritySettings{}, ErrNotFound
	}
	if err != nil {
		return SecuritySettings{}, fmt.Errorf("read security settings: %w", err)
	}
	out.InstanceEncryptBodiesAtRest = s.encryptBodiesDefault
	return out, nil
}

// UpdateSecuritySettings updates a project's security policy and writes both
// an event-log audit entry and a durable hash-chained audit record without
// ever recording the SIEM URL.
func (s *Store) UpdateSecuritySettings(ctx context.Context, projectID string, u SecuritySettingsUpdate, actor EventActor) (SecuritySettings, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SecuritySettings{}, fmt.Errorf("begin security settings: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var cur SecuritySettings
	var siemEnc []byte
	err = tx.QueryRow(ctx, `
		SELECT require_totp, encrypt_bodies_at_rest, siem_enabled, siem_webhook_url_encrypted, siem_last_seq
		FROM projects WHERE id = $1 FOR UPDATE`, projectID,
	).Scan(&cur.RequireTOTP, &cur.EncryptBodiesAtRest, &cur.SIEMEnabled, &siemEnc, &cur.SIEMLastSeq)
	if errors.Is(err, pgx.ErrNoRows) {
		return SecuritySettings{}, ErrNotFound
	}
	if err != nil {
		return SecuritySettings{}, fmt.Errorf("read security settings for update: %w", err)
	}
	if u.RequireTOTP != nil {
		cur.RequireTOTP = *u.RequireTOTP
	}
	if u.EncryptBodiesAtRest != nil {
		cur.EncryptBodiesAtRest = *u.EncryptBodiesAtRest
	}
	if u.SIEMEnabled != nil {
		cur.SIEMEnabled = *u.SIEMEnabled
	}
	if u.ClearSIEMURL {
		siemEnc = nil
	} else if len(u.SIEMWebhookURLEnc) > 0 {
		siemEnc = u.SIEMWebhookURLEnc
	}
	cur.SIEMWebhookSet = len(siemEnc) > 0
	cur.InstanceEncryptBodiesAtRest = s.encryptBodiesDefault

	if _, err := tx.Exec(ctx, `
		UPDATE projects
		SET require_totp = $2, encrypt_bodies_at_rest = $3, siem_enabled = $4, siem_webhook_url_encrypted = $5
		WHERE id = $1`, projectID, cur.RequireTOTP, cur.EncryptBodiesAtRest, cur.SIEMEnabled, siemEnc,
	); err != nil {
		return SecuritySettings{}, fmt.Errorf("update security settings: %w", err)
	}

	details := map[string]any{
		"require_totp":           cur.RequireTOTP,
		"encrypt_bodies_at_rest": cur.EncryptBodiesAtRest,
		"siem_enabled":           cur.SIEMEnabled,
		"siem_webhook_set":       cur.SIEMWebhookSet,
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "settings.security_changed", "project", projectID, details, actor); err != nil {
		return SecuritySettings{}, err
	}
	actorType, actorID := "system", ""
	if actor.UserID != "" {
		actorType, actorID = "user", actor.UserID
	} else if actor.APIKeyID != "" {
		actorType, actorID = "api_key", actor.APIKeyID
	}
	rawDetails, _ := json.Marshal(details)
	pid := projectID
	if _, err := AppendAuditRecordTx(ctx, tx, AuditRecordInput{
		ProjectID:    &pid,
		ActorType:    actorType,
		ActorID:      actorID,
		ActorIP:      actor.IP,
		Action:       "settings.security_changed",
		ResourceType: "project",
		ResourceID:   projectID,
		Details:      rawDetails,
	}); err != nil {
		return SecuritySettings{}, fmt.Errorf("append security settings audit record: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return SecuritySettings{}, fmt.Errorf("commit security settings: %w", err)
	}
	return cur, nil
}

// ListSIEMTargets returns projects with SIEM forwarding enabled and a sealed URL.
func (s *Store) ListSIEMTargets(ctx context.Context) ([]SIEMProjectTarget, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id, siem_webhook_url_encrypted, siem_last_seq
		FROM projects
		WHERE siem_enabled = true
		  AND siem_webhook_url_encrypted IS NOT NULL
		  AND octet_length(siem_webhook_url_encrypted) > 0`)
	if err != nil {
		return nil, fmt.Errorf("list siem targets: %w", err)
	}
	defer rows.Close()
	var out []SIEMProjectTarget
	for rows.Next() {
		var t SIEMProjectTarget
		if err := rows.Scan(&t.ProjectID, &t.WebhookURLEnc, &t.LastSeq); err != nil {
			return nil, fmt.Errorf("scan siem target: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ListAuditRecordsAfterSeq returns up to limit durable audit records for
// projectID with seq > afterSeq in ascending chain order.
func (s *Store) ListAuditRecordsAfterSeq(ctx context.Context, projectID string, afterSeq int64, limit int) ([]AuditRecord, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(ctx, `
		SELECT `+auditRecordColumns+`
		FROM audit_records
		WHERE project_id = $1 AND seq > $2
		ORDER BY seq ASC
		LIMIT $3`, projectID, afterSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("list audit records after seq: %w", err)
	}
	defer rows.Close()
	var out []AuditRecord
	for rows.Next() {
		rec, err := scanAuditRecord(rows)
		if err != nil {
			return nil, fmt.Errorf("scan audit record after seq: %w", err)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// AdvanceSIEMCursor moves projects.siem_last_seq forward monotonically.
func (s *Store) AdvanceSIEMCursor(ctx context.Context, projectID string, seq int64) error {
	if _, err := s.db.Exec(ctx, `
		UPDATE projects SET siem_last_seq = GREATEST(siem_last_seq, $2) WHERE id = $1`, projectID, seq); err != nil {
		return fmt.Errorf("advance siem cursor: %w", err)
	}
	return nil
}
