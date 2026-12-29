package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// ErrInvalidUsageLimits reports a usage-limit value outside its allowed range.
var ErrInvalidUsageLimits = errors.New("invalid usage limits")

// UsageLimits are a project's spending guardrails: a monthly live-email cap
// (0 = none), per-project daily SMS/voice caps (0 = instance default) and the
// monthly usage alert percentage (0 = off).
type UsageLimits struct {
	MonthlyMessageLimit int `json:"monthly_message_limit"`
	SMSDailyLimit       int `json:"sms_daily_limit"`
	VoiceDailyLimit     int `json:"voice_daily_limit"`
	UsageAlertPercent   int `json:"usage_alert_percent"`
}

// UsageLimitsPatch leaves nil fields unchanged.
type UsageLimitsPatch struct {
	MonthlyMessageLimit *int `json:"monthly_message_limit"`
	SMSDailyLimit       *int `json:"sms_daily_limit"`
	VoiceDailyLimit     *int `json:"voice_daily_limit"`
	UsageAlertPercent   *int `json:"usage_alert_percent"`
}

const usageLimitsColumns = `monthly_message_limit, sms_daily_limit, voice_daily_limit, usage_alert_percent`

func scanUsageLimits(row pgx.Row) (UsageLimits, error) {
	var u UsageLimits
	err := row.Scan(&u.MonthlyMessageLimit, &u.SMSDailyLimit, &u.VoiceDailyLimit, &u.UsageAlertPercent)
	return u, err
}

func (u UsageLimits) valid() bool {
	return u.MonthlyMessageLimit >= 0 && u.MonthlyMessageLimit <= 100_000_000 &&
		u.SMSDailyLimit >= 0 && u.SMSDailyLimit <= 100_000 &&
		u.VoiceDailyLimit >= 0 && u.VoiceDailyLimit <= 100_000 &&
		u.UsageAlertPercent >= 0 && u.UsageAlertPercent <= 100
}

// GetUsageLimits reads a project's configured usage limits.
func (s *Store) GetUsageLimits(ctx context.Context, projectID string) (UsageLimits, error) {
	u, err := scanUsageLimits(s.db.QueryRow(ctx, `SELECT `+usageLimitsColumns+` FROM projects WHERE id = $1`, projectID))
	if errors.Is(err, pgx.ErrNoRows) {
		return UsageLimits{}, ErrNotFound
	}
	if err != nil {
		return UsageLimits{}, fmt.Errorf("read usage limits: %w", err)
	}
	return u, nil
}

// PatchUsageLimits applies a partial update, validates the merged values and
// records the change on the audit log.
func (s *Store) PatchUsageLimits(ctx context.Context, projectID string, p UsageLimitsPatch, actor EventActor) (UsageLimits, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return UsageLimits{}, fmt.Errorf("begin usage limits: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	u, err := scanUsageLimits(tx.QueryRow(ctx, `SELECT `+usageLimitsColumns+` FROM projects WHERE id = $1 FOR UPDATE`, projectID))
	if errors.Is(err, pgx.ErrNoRows) {
		return UsageLimits{}, ErrNotFound
	}
	if err != nil {
		return UsageLimits{}, fmt.Errorf("read usage limits for update: %w", err)
	}
	for _, f := range []struct{ dst, src *int }{
		{&u.MonthlyMessageLimit, p.MonthlyMessageLimit},
		{&u.SMSDailyLimit, p.SMSDailyLimit},
		{&u.VoiceDailyLimit, p.VoiceDailyLimit},
		{&u.UsageAlertPercent, p.UsageAlertPercent},
	} {
		if f.src != nil {
			*f.dst = *f.src
		}
	}
	if !u.valid() {
		return UsageLimits{}, ErrInvalidUsageLimits
	}
	if _, err := tx.Exec(ctx, `
		UPDATE projects SET monthly_message_limit = $2, sms_daily_limit = $3, voice_daily_limit = $4, usage_alert_percent = $5
		WHERE id = $1`, projectID, u.MonthlyMessageLimit, u.SMSDailyLimit, u.VoiceDailyLimit, u.UsageAlertPercent); err != nil {
		return UsageLimits{}, fmt.Errorf("set usage limits: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "settings.usage_limits_changed", "project", projectID, map[string]any{
		"monthly_message_limit": u.MonthlyMessageLimit,
		"sms_daily_limit":       u.SMSDailyLimit,
		"voice_daily_limit":     u.VoiceDailyLimit,
		"usage_alert_percent":   u.UsageAlertPercent,
	}, actor); err != nil {
		return UsageLimits{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return UsageLimits{}, fmt.Errorf("commit usage limits: %w", err)
	}
	return u, nil
}

// EffectiveDailyCap combines an instance cap with a project override. Zero
// means unlimited on either side; when both are set the lower one wins so a
// project cannot loosen the operator ceiling.
func EffectiveDailyCap(instanceCap, projectCap int) int {
	if projectCap <= 0 {
		return instanceCap
	}
	if instanceCap <= 0 || projectCap < instanceCap {
		return projectCap
	}
	return instanceCap
}

func dailyCapTx(ctx context.Context, tx pgx.Tx, projectID, column string, instanceCap int) (int, error) {
	var projectCap int
	err := tx.QueryRow(ctx, `SELECT `+column+` FROM projects WHERE id = $1`, projectID).Scan(&projectCap)
	if errors.Is(err, pgx.ErrNoRows) {
		return instanceCap, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read project daily cap: %w", err)
	}
	return EffectiveDailyCap(instanceCap, projectCap), nil
}

// EffectiveSMSDailyCap returns the SMS daily cap in force for a project.
func (s *Store) EffectiveSMSDailyCap(ctx context.Context, projectID string, instanceCap int) (int, error) {
	return s.effectiveDailyCap(ctx, projectID, "sms_daily_limit", instanceCap)
}

// EffectiveVoiceDailyCap returns the voice daily cap in force for a project.
func (s *Store) EffectiveVoiceDailyCap(ctx context.Context, projectID string, instanceCap int) (int, error) {
	return s.effectiveDailyCap(ctx, projectID, "voice_daily_limit", instanceCap)
}

func (s *Store) effectiveDailyCap(ctx context.Context, projectID, column string, instanceCap int) (int, error) {
	var projectCap int
	err := s.db.QueryRow(ctx, `SELECT `+column+` FROM projects WHERE id = $1`, projectID).Scan(&projectCap)
	if errors.Is(err, pgx.ErrNoRows) {
		return instanceCap, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read project daily cap: %w", err)
	}
	return EffectiveDailyCap(instanceCap, projectCap), nil
}

// ProjectMonthlyUsage counts this project's live emails this UTC month when
// the project has its own monthly cap; Limit is nil when none is configured.
func (s *Store) ProjectMonthlyUsage(ctx context.Context, projectID string) (OrgMonthlyUsage, error) {
	return projectMonthlyUsage(ctx, s.db, projectID)
}

func projectMonthlyUsage(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, projectID string) (OrgMonthlyUsage, error) {
	var usage OrgMonthlyUsage
	var limit int
	err := db.QueryRow(ctx, `SELECT monthly_message_limit FROM projects WHERE id = $1`, projectID).Scan(&limit)
	if errors.Is(err, pgx.ErrNoRows) {
		return usage, nil
	}
	if err != nil {
		return usage, fmt.Errorf("read project monthly limit: %w", err)
	}
	if limit <= 0 {
		return usage, nil
	}
	var used int
	err = db.QueryRow(ctx, `
		SELECT count(*) FROM emails
		WHERE project_id = $1 AND mode = 'live' AND created_at >= date_trunc('month', now(), 'UTC')`, projectID).Scan(&used)
	if err != nil {
		return usage, fmt.Errorf("count project monthly emails: %w", err)
	}
	return OrgMonthlyUsage{Limit: &limit, Used: used}, nil
}

// ProjectQuotaExceeded reports whether the project's own monthly limit is set
// and reached by this UTC month's live sends.
func (s *Store) ProjectQuotaExceeded(ctx context.Context, projectID string) (bool, error) {
	usage, err := projectMonthlyUsage(ctx, s.db, projectID)
	return usage.Limit != nil && usage.Used >= *usage.Limit, err
}

// UsageAlertInput is the monthly usage snapshot the alert evaluator compares
// against the project's alert percentage.
type UsageAlertInput struct {
	Percent      int
	ProjectLimit int
	ProjectUsed  int
	OrgLimit     int
	OrgUsed      int
}

// UsageAlertInput reads the project's alert percentage and both monthly limits
// and usage counts.
func (s *Store) UsageAlertInput(ctx context.Context, projectID string) (UsageAlertInput, error) {
	var in UsageAlertInput
	err := s.db.QueryRow(ctx, `SELECT usage_alert_percent FROM projects WHERE id = $1`, projectID).Scan(&in.Percent)
	if errors.Is(err, pgx.ErrNoRows) {
		return in, ErrNotFound
	}
	if err != nil {
		return in, fmt.Errorf("read usage alert percent: %w", err)
	}
	if in.Percent <= 0 {
		return in, nil
	}
	org, err := organizationUsage(ctx, s.db, projectID)
	if err != nil {
		return in, err
	}
	if org.Limit != nil {
		in.OrgLimit, in.OrgUsed = *org.Limit, org.Used
	}
	proj, err := projectMonthlyUsage(ctx, s.db, projectID)
	if err != nil {
		return in, err
	}
	if proj.Limit != nil {
		in.ProjectLimit, in.ProjectUsed = *proj.Limit, proj.Used
	}
	return in, nil
}
