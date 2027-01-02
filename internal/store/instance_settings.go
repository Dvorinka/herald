package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Dvorinka/herald/internal/secret"
)

// InstanceSettingRow is a raw persisted override row (value_encrypted is only
// decrypted via ListInstanceSettingsDecoded).
type InstanceSettingRow struct {
	ID             string
	Key            string
	ValueText      *string
	ValueEncrypted []byte
	UpdatedAt      time.Time
	UpdatedBy      string
}

// SetEncryptBodiesDefault toggles the in-memory default encryption policy
// (used by hot reload when HERALD_ENCRYPT_BODIES_AT_REST changes).
func (s *Store) SetEncryptBodiesDefault(enabled bool) {
	s.encryptBodiesDefault = enabled
}

// ListInstanceSettings returns all raw instance_settings rows.
func (s *Store) ListInstanceSettings(ctx context.Context) ([]InstanceSettingRow, error) {
	rows, err := s.db.Query(ctx, `SELECT id, key, value_text, value_encrypted, updated_at, updated_by FROM instance_settings ORDER BY key ASC`)
	if err != nil {
		return nil, fmt.Errorf("list instance settings: %w", err)
	}
	defer rows.Close()
	var out []InstanceSettingRow
	for rows.Next() {
		var r InstanceSettingRow
		if err := rows.Scan(&r.ID, &r.Key, &r.ValueText, &r.ValueEncrypted, &r.UpdatedAt, &r.UpdatedBy); err != nil {
			return nil, fmt.Errorf("scan instance setting: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpsertInstanceSetting persists an override (sealing secret values) and
// records a durable audit record without leaking secret contents.
func (s *Store) UpsertInstanceSetting(ctx context.Context, key, value string, isSecret bool, kr *secret.Keyring, fallbackKey secret.Key, actor EventActor) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin upsert instance setting: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var textVal *string
	var encVal []byte
	if isSecret {
		if value != "" {
			sealed, err := secret.SealWith(kr, fallbackKey, []byte(value))
			if err != nil {
				return fmt.Errorf("seal instance setting %s: %w", key, err)
			}
			encVal = sealed
		}
	} else {
		v := value
		textVal = &v
	}
	updatedBy := actor.UserID
	if updatedBy == "" {
		updatedBy = actor.APIKeyID
	}
	rowID := "set_" + key
	if _, err := tx.Exec(ctx, `
		INSERT INTO instance_settings (id, key, value_text, value_encrypted, updated_at, updated_by)
		VALUES ($1, $2, $3, $4, now(), $5)
		ON CONFLICT (key) DO UPDATE
		SET value_text = EXCLUDED.value_text,
		    value_encrypted = EXCLUDED.value_encrypted,
		    updated_at = now(),
		    updated_by = EXCLUDED.updated_by`,
		rowID, key, textVal, encVal, updatedBy,
	); err != nil {
		return fmt.Errorf("upsert instance setting %s: %w", key, err)
	}

	detailsMap := map[string]any{"key": key, "secret": isSecret}
	if !isSecret {
		detailsMap["value"] = value
	} else {
		detailsMap["secret_set"] = len(encVal) > 0
	}
	details, _ := json.Marshal(detailsMap)
	actorType, actorID := "system", ""
	if actor.UserID != "" {
		actorType, actorID = "user", actor.UserID
	} else if actor.APIKeyID != "" {
		actorType, actorID = "api_key", actor.APIKeyID
	}
	if _, err := AppendAuditRecordTx(ctx, tx, AuditRecordInput{
		ActorType:    actorType,
		ActorID:      actorID,
		ActorIP:      actor.IP,
		Action:       "settings.instance_updated",
		ResourceType: "instance_setting",
		ResourceID:   key,
		Details:      details,
	}); err != nil {
		return fmt.Errorf("audit instance setting %s: %w", key, err)
	}
	return tx.Commit(ctx)
}

// DeleteInstanceSetting removes an explicit override and records a durable audit entry.
func (s *Store) DeleteInstanceSetting(ctx context.Context, key string, actor EventActor) (bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin delete instance setting: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `DELETE FROM instance_settings WHERE key = $1`, key)
	if err != nil {
		return false, fmt.Errorf("delete instance setting %s: %w", key, err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	details, _ := json.Marshal(map[string]any{"key": key})
	actorType, actorID := "system", ""
	if actor.UserID != "" {
		actorType, actorID = "user", actor.UserID
	} else if actor.APIKeyID != "" {
		actorType, actorID = "api_key", actor.APIKeyID
	}
	if _, err := AppendAuditRecordTx(ctx, tx, AuditRecordInput{
		ActorType:    actorType,
		ActorID:      actorID,
		ActorIP:      actor.IP,
		Action:       "settings.instance_unset",
		ResourceType: "instance_setting",
		ResourceID:   key,
		Details:      details,
	}); err != nil {
		return false, fmt.Errorf("audit unset instance setting %s: %w", key, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}
