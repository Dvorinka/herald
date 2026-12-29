package store

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// AlertThresholds are a project's dashboard alert levels for the stats
// overview, as fractions (0.02 = 2%), plus the v0.5 alert delivery targets:
// AlertEmails are mailed on a breach and AlertWebhookURL is POSTed a JSON
// notice. Defaults preserve the constants the stats handler previously
// hardcoded.
// DefaultAlertMinSampleSize is the default minimum number of live sent emails
// in the evaluation window before bounce/complaint rate alerts fire.
const DefaultAlertMinSampleSize = 50

// MaxAlertMinSampleSize bounds configurable minimum sample sizes.
const MaxAlertMinSampleSize = 100000

type AlertThresholds struct {
	BounceRate      float64  `json:"bounce_rate"`
	ComplaintRate   float64  `json:"complaint_rate"`
	MinSampleSize   int      `json:"min_sample_size"`
	AlertEmails     []string `json:"alert_emails"`
	AlertWebhookURL string   `json:"alert_webhook_url"`
}

var ErrInvalidThresholds = errors.New("invalid alert thresholds")

// MaxAlertEmails caps the delivery list a project can configure.
const MaxAlertEmails = 20

func validRate(v float64) bool { return v > 0 && v <= 1 }

// NormalizeAlertEmails validates plain mailboxes and returns them lowercased
// and deduplicated, in first-seen order. An empty list is valid (no mail
// delivery); anything else malformed is ErrInvalidThresholds.
func NormalizeAlertEmails(raw []string) ([]string, error) {
	if raw == nil {
		return []string{}, nil
	}
	if len(raw) > MaxAlertEmails {
		return nil, ErrInvalidThresholds
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, v := range raw {
		s := strings.TrimSpace(v)
		if s == "" || utf8.RuneCountInString(s) > 320 || strings.ContainsAny(s, "<>") {
			return nil, ErrInvalidThresholds
		}
		a, err := mail.ParseAddress(s)
		if err != nil || a.Name != "" || !strings.EqualFold(a.Address, s) {
			return nil, ErrInvalidThresholds
		}
		local, domain, ok := strings.Cut(a.Address, "@")
		if !ok || local == "" || domain == "" {
			return nil, ErrInvalidThresholds
		}
		addr := strings.ToLower(a.Address)
		if !seen[addr] {
			seen[addr] = true
			out = append(out, addr)
		}
	}
	return out, nil
}

// ValidAlertWebhookURL reports the syntactic shape the alert webhook needs:
// empty (cleared) or an http/https URL with a host. The API handler adds the
// netguard resolution check (public addresses only), like webhook endpoints.
func ValidAlertWebhookURL(raw string) bool {
	if raw == "" {
		return true
	}
	if utf8.RuneCountInString(raw) > 2048 {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != ""
}

const alertThresholdColumns = `alert_bounce_rate, alert_complaint_rate, alert_min_sample_size, alert_emails, alert_webhook_url`

func scanAlertThresholds(row pgx.Row) (AlertThresholds, error) {
	var r AlertThresholds
	err := row.Scan(&r.BounceRate, &r.ComplaintRate, &r.MinSampleSize, &r.AlertEmails, &r.AlertWebhookURL)
	if r.AlertEmails == nil {
		r.AlertEmails = []string{}
	}
	return r, err
}

func (s *Store) GetAlertThresholds(ctx context.Context, projectID string) (AlertThresholds, error) {
	r, err := scanAlertThresholds(s.db.QueryRow(ctx, `SELECT `+alertThresholdColumns+` FROM projects WHERE id = $1`, projectID))
	if errors.Is(err, pgx.ErrNoRows) {
		return AlertThresholds{}, ErrNotFound
	}
	if err != nil {
		return AlertThresholds{}, fmt.Errorf("read alert thresholds: %w", err)
	}
	return r, nil
}

func (s *Store) SetAlertThresholds(ctx context.Context, projectID string, r AlertThresholds, actor EventActor) (AlertThresholds, error) {
	if !validRate(r.BounceRate) || !validRate(r.ComplaintRate) {
		return AlertThresholds{}, ErrInvalidThresholds
	}
	minSample := r.MinSampleSize
	if minSample == 0 {
		minSample = DefaultAlertMinSampleSize
	}
	if minSample < 1 || minSample > MaxAlertMinSampleSize {
		return AlertThresholds{}, ErrInvalidThresholds
	}
	emails, err := NormalizeAlertEmails(r.AlertEmails)
	if err != nil || !ValidAlertWebhookURL(r.AlertWebhookURL) {
		return AlertThresholds{}, ErrInvalidThresholds
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return AlertThresholds{}, fmt.Errorf("begin set alert thresholds: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	out, err := scanAlertThresholds(tx.QueryRow(ctx, `
		UPDATE projects SET alert_bounce_rate = $2, alert_complaint_rate = $3, alert_min_sample_size = $4, alert_emails = $5, alert_webhook_url = $6
		WHERE id = $1 RETURNING `+alertThresholdColumns, projectID, r.BounceRate, r.ComplaintRate, minSample, emails, r.AlertWebhookURL))
	if errors.Is(err, pgx.ErrNoRows) {
		return AlertThresholds{}, ErrNotFound
	}
	if err != nil {
		return AlertThresholds{}, fmt.Errorf("set alert thresholds: %w", err)
	}
	// The alert webhook URL never enters the audit row: it can carry a
	// token, and the rates plus target counts say what changed without it.
	if _, err := insertEventActorTx(ctx, tx, projectID, "settings.alert_thresholds_changed", "project", projectID, map[string]any{
		"bounce_rate": out.BounceRate, "complaint_rate": out.ComplaintRate, "min_sample_size": out.MinSampleSize, "alert_emails": len(emails),
	}, actor); err != nil {
		return AlertThresholds{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return AlertThresholds{}, fmt.Errorf("commit set alert thresholds: %w", err)
	}
	return out, nil
}

// AlertTarget is one project's thresholds plus delivery targets, as the
// alert evaluator consumes them. Projects with no target are skipped by the
// evaluator rather than returned here.
type AlertTarget struct {
	ProjectID  string
	Slug       string
	Name       string
	Thresholds AlertThresholds
}

// ListAlertTargets returns every project with at least one delivery target
// configured (a mail address or a webhook URL), oldest first.
func (s *Store) ListAlertTargets(ctx context.Context) ([]AlertTarget, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id, slug, name, `+alertThresholdColumns+`
		FROM projects
		WHERE coalesce(array_length(alert_emails, 1), 0) > 0 OR alert_webhook_url <> ''
		ORDER BY created_at, slug`)
	if err != nil {
		return nil, fmt.Errorf("list alert targets: %w", err)
	}
	defer rows.Close()
	var out []AlertTarget
	for rows.Next() {
		var t AlertTarget
		if err := rows.Scan(&t.ProjectID, &t.Slug, &t.Name, &t.Thresholds.BounceRate, &t.Thresholds.ComplaintRate, &t.Thresholds.MinSampleSize, &t.Thresholds.AlertEmails, &t.Thresholds.AlertWebhookURL); err != nil {
			return nil, fmt.Errorf("scan alert target: %w", err)
		}
		if t.Thresholds.AlertEmails == nil {
			t.Thresholds.AlertEmails = []string{}
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// AlertState is the evaluator's dedup record for one (project, kind): a row
// with ClearedAt nil is an active firing; a cleared row is the record of the
// last episode and lets the next breach fire again.
type AlertState struct {
	ProjectID string
	Kind      string // "bounce_rate" | "complaint_rate" | "dns_drift" | "domain_blocklisted"
	FiredAt   time.Time
	ClearedAt *time.Time
	LastRate  float64
}

const alertStateColumns = `project_id, kind, fired_at, cleared_at, last_rate`

func scanAlertState(row pgx.Row) (AlertState, error) {
	var a AlertState
	err := row.Scan(&a.ProjectID, &a.Kind, &a.FiredAt, &a.ClearedAt, &a.LastRate)
	return a, err
}

// GetAlertState returns the project's state for kind, or ErrNotFound when
// the kind has never breached.
func (s *Store) GetAlertState(ctx context.Context, projectID, kind string) (AlertState, error) {
	a, err := scanAlertState(s.db.QueryRow(ctx, `SELECT `+alertStateColumns+` FROM alert_states WHERE project_id = $1 AND kind = $2`, projectID, kind))
	if errors.Is(err, pgx.ErrNoRows) {
		return AlertState{}, ErrNotFound
	}
	if err != nil {
		return AlertState{}, fmt.Errorf("read alert state: %w", err)
	}
	return a, nil
}

// TryFireAlertState records a firing at `at` for rate and reports whether
// this call started a new episode: true when no row existed or the previous
// episode had cleared. While an episode is active it only refreshes
// last_rate and reports false, so concurrent evaluators deliver once. The
// upsert's WHERE makes the claim atomic in Postgres.
func (s *Store) TryFireAlertState(ctx context.Context, projectID, kind string, rate float64, at time.Time) (AlertState, bool, error) {
	a, err := scanAlertState(s.db.QueryRow(ctx, `
		INSERT INTO alert_states (project_id, kind, fired_at, cleared_at, last_rate)
		VALUES ($1, $2, $3, NULL, $4)
		ON CONFLICT (project_id, kind) DO UPDATE
			SET fired_at = EXCLUDED.fired_at, cleared_at = NULL, last_rate = EXCLUDED.last_rate
			WHERE alert_states.cleared_at IS NOT NULL
		RETURNING `+alertStateColumns, projectID, kind, at, rate))
	if errors.Is(err, pgx.ErrNoRows) {
		// An active episode owns the row; refresh its last_rate.
		if _, uerr := s.db.Exec(ctx, `UPDATE alert_states SET last_rate = $3 WHERE project_id = $1 AND kind = $2 AND cleared_at IS NULL`, projectID, kind, rate); uerr != nil {
			return AlertState{}, false, fmt.Errorf("refresh alert state: %w", uerr)
		}
		a, err = s.GetAlertState(ctx, projectID, kind)
		if err != nil {
			return AlertState{}, false, err
		}
		return a, false, nil
	}
	if err != nil {
		return AlertState{}, false, fmt.Errorf("fire alert state: %w", err)
	}
	return a, true, nil
}

// ClearAlertState ends the active episode for kind at `at` with the rate
// that fell back under its threshold. It is a no-op when nothing is active;
// the evaluator reads GetAlertState first to decide whether to call it.
func (s *Store) ClearAlertState(ctx context.Context, projectID, kind string, rate float64, at time.Time) error {
	if _, err := s.db.Exec(ctx, `
		UPDATE alert_states SET cleared_at = $3, last_rate = $4
		WHERE project_id = $1 AND kind = $2 AND cleared_at IS NULL`, projectID, kind, at, rate); err != nil {
		return fmt.Errorf("clear alert state: %w", err)
	}
	return nil
}
