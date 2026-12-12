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

// InboundRouteHeaderCondition matches one header: name case-insensitive,
// value (when given) a case-insensitive substring.
type InboundRouteHeaderCondition struct {
	Name          string `json:"name"`
	ValueContains string `json:"value_contains,omitempty"`
}

// InboundRouteConditions is the saved match shape. All present conditions
// must hold (AND); the empty object is a catch-all.
type InboundRouteConditions struct {
	Recipient       string                       `json:"recipient,omitempty"`
	Sender          string                       `json:"sender,omitempty"`
	SenderDomain    string                       `json:"sender_domain,omitempty"`
	SubjectContains string                       `json:"subject_contains,omitempty"`
	Header          *InboundRouteHeaderCondition `json:"header,omitempty"`
}

// InboundRouteActionConfig carries the action's configuration. Each
// action uses at most one field: webhook uses endpoint_id, forward
// uses forward_to; store/drop carry none.
type InboundRouteActionConfig struct {
	EndpointID string `json:"endpoint_id,omitempty"`
	ForwardTo  string `json:"forward_to,omitempty"`
}

// InboundRoute is one ordered routing rule: the first enabled matching
// rule wins at ingest (see MatchInboundRoute).
type InboundRoute struct {
	ID           string
	ProjectID    string
	Position     int
	Enabled      bool
	Name         string
	Conditions   InboundRouteConditions
	Action       string // webhook | store | drop | forward
	ActionConfig InboundRouteActionConfig
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

const inboundRouteColumns = `id, project_id, position, enabled, name, conditions, action, action_config, created_at, updated_at`

func scanInboundRoute(row pgx.Row) (InboundRoute, error) {
	var r InboundRoute
	var condRaw, cfgRaw []byte
	err := row.Scan(&r.ID, &r.ProjectID, &r.Position, &r.Enabled, &r.Name, &condRaw, &r.Action, &cfgRaw, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		return InboundRoute{}, err
	}
	// Stored conditions/config were validated on write.
	if len(condRaw) > 0 {
		_ = json.Unmarshal(condRaw, &r.Conditions)
	}
	if len(cfgRaw) > 0 {
		_ = json.Unmarshal(cfgRaw, &r.ActionConfig)
	}
	return r, nil
}

func marshalRouteJSON(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("inbound route json: %w", err)
	}
	return raw, nil
}

// CreateInboundRoute inserts one rule. A nil position appends after the
// project's current maximum.
func (s *Store) CreateInboundRoute(ctx context.Context, projectID, name string, position *int, enabled bool, cond InboundRouteConditions, action string, cfg InboundRouteActionConfig) (InboundRoute, error) {
	condRaw, err := marshalRouteJSON(cond)
	if err != nil {
		return InboundRoute{}, err
	}
	cfgRaw, err := marshalRouteJSON(cfg)
	if err != nil {
		return InboundRoute{}, err
	}
	r := InboundRoute{ID: id.New("inr"), ProjectID: projectID, Name: name, Enabled: enabled, Conditions: cond, Action: action, ActionConfig: cfg}
	pos := 0
	if position != nil {
		pos = *position
	} else {
		var max *int
		if err := s.db.QueryRow(ctx, `SELECT max(position) FROM inbound_routes WHERE project_id = $1`, projectID).Scan(&max); err != nil {
			return InboundRoute{}, fmt.Errorf("read max inbound route position: %w", err)
		}
		if max != nil {
			pos = *max + 1
		}
	}
	r.Position = pos
	if err := s.db.QueryRow(ctx, `
		INSERT INTO inbound_routes (id, project_id, position, enabled, name, conditions, action, action_config)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING created_at, updated_at`,
		r.ID, projectID, pos, enabled, name, condRaw, action, cfgRaw).Scan(&r.CreatedAt, &r.UpdatedAt); err != nil {
		return InboundRoute{}, fmt.Errorf("create inbound route: %w", err)
	}
	return r, nil
}

func (s *Store) GetInboundRoute(ctx context.Context, projectID, routeID string) (InboundRoute, error) {
	r, err := scanInboundRoute(s.db.QueryRow(ctx, `SELECT `+inboundRouteColumns+` FROM inbound_routes WHERE project_id = $1 AND id = $2`, projectID, routeID))
	if errors.Is(err, pgx.ErrNoRows) {
		return InboundRoute{}, ErrNotFound
	}
	if err != nil {
		return InboundRoute{}, fmt.Errorf("read inbound route: %w", err)
	}
	return r, nil
}

// ListInboundRoutes returns every rule in evaluation order.
func (s *Store) ListInboundRoutes(ctx context.Context, projectID string) ([]InboundRoute, error) {
	rows, err := s.db.Query(ctx, `SELECT `+inboundRouteColumns+` FROM inbound_routes
		WHERE project_id = $1 ORDER BY position ASC, created_at ASC, id ASC`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list inbound routes: %w", err)
	}
	defer rows.Close()
	out := []InboundRoute{}
	for rows.Next() {
		r, err := scanInboundRoute(rows)
		if err != nil {
			return nil, fmt.Errorf("scan inbound route: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListEnabledInboundRoutes returns the enabled rules in evaluation order.
func (s *Store) ListEnabledInboundRoutes(ctx context.Context, projectID string) ([]InboundRoute, error) {
	rows, err := s.db.Query(ctx, `SELECT `+inboundRouteColumns+` FROM inbound_routes
		WHERE project_id = $1 AND enabled ORDER BY position ASC, created_at ASC, id ASC`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list enabled inbound routes: %w", err)
	}
	defer rows.Close()
	out := []InboundRoute{}
	for rows.Next() {
		r, err := scanInboundRoute(rows)
		if err != nil {
			return nil, fmt.Errorf("scan inbound route: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpdateInboundRoute replaces the rule's fields with the merged values the
// caller validated.
func (s *Store) UpdateInboundRoute(ctx context.Context, projectID, routeID string, r InboundRoute) (InboundRoute, error) {
	condRaw, err := marshalRouteJSON(r.Conditions)
	if err != nil {
		return InboundRoute{}, err
	}
	cfgRaw, err := marshalRouteJSON(r.ActionConfig)
	if err != nil {
		return InboundRoute{}, err
	}
	updated, err := scanInboundRoute(s.db.QueryRow(ctx, `
		UPDATE inbound_routes SET position = $3, enabled = $4, name = $5, conditions = $6, action = $7, action_config = $8, updated_at = now()
		WHERE project_id = $1 AND id = $2 RETURNING `+inboundRouteColumns,
		projectID, routeID, r.Position, r.Enabled, r.Name, condRaw, r.Action, cfgRaw))
	if errors.Is(err, pgx.ErrNoRows) {
		return InboundRoute{}, ErrNotFound
	}
	if err != nil {
		return InboundRoute{}, fmt.Errorf("update inbound route: %w", err)
	}
	return updated, nil
}

func (s *Store) DeleteInboundRoute(ctx context.Context, projectID, routeID string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM inbound_routes WHERE project_id = $1 AND id = $2`, projectID, routeID)
	if err != nil {
		return fmt.Errorf("delete inbound route: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// senderMailboxOf extracts the mailbox from a From value: the address in
// trailing <...> when present, else the trimmed value. Mirrors the
// inboundMailbox SQL used by the list filters.
func senderMailboxOf(from string) string {
	v := strings.TrimSpace(from)
	if strings.HasSuffix(v, ">") {
		if i := strings.LastIndex(v, "<"); i >= 0 {
			return strings.TrimSpace(v[i+1 : len(v)-1])
		}
	}
	return v
}

func inboundRouteMatches(r InboundRoute, envelope []string, parsed InboundParsed) bool {
	c := r.Conditions
	if c.Recipient != "" {
		want := strings.ToLower(c.Recipient)
		found := false
		for _, rcpt := range append(append([]string{}, envelope...), parsed.To...) {
			if strings.EqualFold(rcpt, want) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if c.Sender != "" || c.SenderDomain != "" {
		if parsed.From == nil {
			return false
		}
		mailbox := senderMailboxOf(*parsed.From)
		if c.Sender != "" && !strings.EqualFold(mailbox, c.Sender) {
			return false
		}
		if c.SenderDomain != "" {
			at := strings.LastIndex(mailbox, "@")
			if at < 0 || !strings.EqualFold(mailbox[at+1:], c.SenderDomain) {
				return false
			}
		}
	}
	if c.SubjectContains != "" {
		if parsed.Subject == nil || !strings.Contains(strings.ToLower(*parsed.Subject), strings.ToLower(c.SubjectContains)) {
			return false
		}
	}
	if c.Header != nil {
		found := false
		for _, h := range parsed.Headers {
			if !strings.EqualFold(h["name"], c.Header.Name) {
				continue
			}
			if c.Header.ValueContains == "" || strings.Contains(strings.ToLower(h["value"]), strings.ToLower(c.Header.ValueContains)) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// MatchInboundRoute returns the first enabled rule matching the message,
// in evaluation order. A parse failure carries no trustworthy fields, so
// no rule matches it.
func (s *Store) MatchInboundRoute(ctx context.Context, projectID string, envelope []string, parsed InboundParsed) (*InboundRoute, error) {
	if parsed.ParseError != nil {
		return nil, nil
	}
	rules, err := s.ListEnabledInboundRoutes(ctx, projectID)
	if err != nil {
		return nil, err
	}
	_, matched := evaluateInboundRouteRules(rules, envelope, parsed)
	return matched, nil
}

// InboundRouteEvaluation is one enabled rule's match verdict against a
// message, in evaluation order.
type InboundRouteEvaluation struct {
	Rule    InboundRoute
	Matched bool
}

// evaluateInboundRouteRules runs every rule through the production
// matcher and reports each verdict plus the first match. It is the one
// evaluation path ingest and the route test endpoint share.
func evaluateInboundRouteRules(rules []InboundRoute, envelope []string, parsed InboundParsed) ([]InboundRouteEvaluation, *InboundRoute) {
	evaluated := make([]InboundRouteEvaluation, 0, len(rules))
	var matched *InboundRoute
	for i := range rules {
		ok := inboundRouteMatches(rules[i], envelope, parsed)
		evaluated = append(evaluated, InboundRouteEvaluation{Rule: rules[i], Matched: ok})
		if ok && matched == nil {
			r := rules[i]
			matched = &r
		}
	}
	return evaluated, matched
}

// EvaluateInboundRoutes evaluates the project's enabled rules against a
// (possibly synthetic) parsed message without persisting anything: every
// verdict in evaluation order, plus the first matching rule (nil when
// none matches). A parse failure carries no trustworthy fields, so no
// rule matches it, mirroring MatchInboundRoute.
func (s *Store) EvaluateInboundRoutes(ctx context.Context, projectID string, envelope []string, parsed InboundParsed) ([]InboundRouteEvaluation, *InboundRoute, error) {
	if parsed.ParseError != nil {
		return []InboundRouteEvaluation{}, nil, nil
	}
	rules, err := s.ListEnabledInboundRoutes(ctx, projectID)
	if err != nil {
		return nil, nil, err
	}
	evaluated, matched := evaluateInboundRouteRules(rules, envelope, parsed)
	return evaluated, matched, nil
}

// recordInboundRouteEvent writes one routing fact on the inbound
// message's timeline. Fan-out is always suppressed: a forward is
// handled by re-sending, not by webhooking (see routeFanout).
func (s *Store) recordInboundRouteEvent(ctx context.Context, projectID, inboundID, typ string, data map[string]any) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := insertEventRoutedTx(ctx, tx, projectID, typ, "inbound", inboundID, data, EventActor{}, "", true); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// RecordRouteForwarded records that a forward rule queued its outbound
// copy (emailID) for the inbound message.
func (s *Store) RecordRouteForwarded(ctx context.Context, projectID, inboundID, routeID, forwardTo, emailID string) error {
	return s.recordInboundRouteEvent(ctx, projectID, inboundID, "inbound.routed", map[string]any{
		"detail":        "Forward rule queued an outbound copy to " + forwardTo,
		"route_rule_id": routeID,
		"action":        "forward",
		"forward_to":    forwardTo,
		"email_id":      emailID,
	})
}

// RecordRouteFailed records that a matched forward rule could not queue
// its outbound copy. Ingest still succeeded; the failure is visible
// here (and in the transport log) instead of failing the push.
func (s *Store) RecordRouteFailed(ctx context.Context, projectID, inboundID, routeID, failure string) error {
	return s.recordInboundRouteEvent(ctx, projectID, inboundID, "inbound.route_failed", map[string]any{
		"detail":        "Forward rule could not queue its outbound copy",
		"route_rule_id": routeID,
		"action":        "forward",
		"response":      failure,
	})
}

// matchInboundRouteTx is MatchInboundRoute inside a transaction, for the
// parse-completion path that re-evaluates against the row it holds locked.
func matchInboundRouteTx(ctx context.Context, tx pgx.Tx, projectID string, envelope []string, parsed InboundParsed) (*InboundRoute, error) {
	if parsed.ParseError != nil {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `SELECT `+inboundRouteColumns+` FROM inbound_routes
		WHERE project_id = $1 AND enabled ORDER BY position ASC, created_at ASC, id ASC`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list enabled inbound routes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanInboundRoute(rows)
		if err != nil {
			return nil, fmt.Errorf("scan inbound route: %w", err)
		}
		if inboundRouteMatches(r, envelope, parsed) {
			return &r, nil
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return nil, nil
}
