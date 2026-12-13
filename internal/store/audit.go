package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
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
	"settings.retention_changed", "settings.tracking_changed", "settings.rate_limits_changed", "settings.alert_thresholds_changed",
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
