package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
)

// DirectWarmupSchedule is one opt-in daily send cap for direct delivery:
// scope "ip" caps a source IP, scope "domain" caps a recipient domain. The
// effective cap for a UTC day ramps from InitialCap by DailyIncrement per day
// since StartDate up to MaxCap.
type DirectWarmupSchedule struct {
	ID             string
	ProjectID      string
	Scope          string
	Target         string
	StartDate      time.Time
	InitialCap     int
	DailyIncrement int
	MaxCap         int
	Enabled        bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

const directWarmupColumns = `id, project_id, scope, target, start_date, initial_cap, daily_increment, max_cap, enabled, created_at, updated_at`

func dateOnlyUTC(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func scanDirectWarmup(row pgx.Row) (DirectWarmupSchedule, error) {
	var s DirectWarmupSchedule
	if err := row.Scan(&s.ID, &s.ProjectID, &s.Scope, &s.Target, &s.StartDate, &s.InitialCap, &s.DailyIncrement, &s.MaxCap, &s.Enabled, &s.CreatedAt, &s.UpdatedAt); err != nil {
		return DirectWarmupSchedule{}, err
	}
	s.StartDate = dateOnlyUTC(s.StartDate)
	return s, nil
}

// DirectWarmupEffectiveCap returns the cap for the UTC day containing at.
func DirectWarmupEffectiveCap(s DirectWarmupSchedule, at time.Time) int {
	day := dateOnlyUTC(at)
	start := dateOnlyUTC(s.StartDate)
	if day.Before(start) {
		return 0
	}
	days := int(day.Sub(start).Hours() / 24)
	cap := s.InitialCap + days*s.DailyIncrement
	if cap > s.MaxCap {
		cap = s.MaxCap
	}
	if cap < 0 {
		cap = 0
	}
	return cap
}

func (s *Store) CreateDirectWarmupSchedule(ctx context.Context, projectID, scope, target string, startDate time.Time, initialCap, dailyIncrement, maxCap int, enabled bool) (DirectWarmupSchedule, error) {
	w := DirectWarmupSchedule{
		ID: id.New("wus"), ProjectID: projectID, Scope: scope, Target: target,
		StartDate: dateOnlyUTC(startDate), InitialCap: initialCap, DailyIncrement: dailyIncrement,
		MaxCap: maxCap, Enabled: enabled,
	}
	if err := s.db.QueryRow(ctx, `
		INSERT INTO direct_warmup_schedules (id, project_id, scope, target, start_date, initial_cap, daily_increment, max_cap, enabled)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING created_at, updated_at`,
		w.ID, projectID, scope, target, w.StartDate, initialCap, dailyIncrement, maxCap, enabled,
	).Scan(&w.CreatedAt, &w.UpdatedAt); err != nil {
		if isUniqueViolation(err) {
			return DirectWarmupSchedule{}, ErrExists
		}
		return DirectWarmupSchedule{}, fmt.Errorf("create direct warmup schedule: %w", err)
	}
	return w, nil
}

func (s *Store) GetDirectWarmupSchedule(ctx context.Context, projectID, scheduleID string) (DirectWarmupSchedule, error) {
	w, err := scanDirectWarmup(s.db.QueryRow(ctx, `SELECT `+directWarmupColumns+` FROM direct_warmup_schedules WHERE project_id = $1 AND id = $2`, projectID, scheduleID))
	if errors.Is(err, pgx.ErrNoRows) {
		return DirectWarmupSchedule{}, ErrNotFound
	}
	if err != nil {
		return DirectWarmupSchedule{}, fmt.Errorf("read direct warmup schedule: %w", err)
	}
	return w, nil
}

func (s *Store) ListDirectWarmupSchedules(ctx context.Context, projectID string) ([]DirectWarmupSchedule, error) {
	rows, err := s.db.Query(ctx, `SELECT `+directWarmupColumns+` FROM direct_warmup_schedules WHERE project_id = $1 ORDER BY scope ASC, target ASC, id ASC`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list direct warmup schedules: %w", err)
	}
	defer rows.Close()
	out := []DirectWarmupSchedule{}
	for rows.Next() {
		w, err := scanDirectWarmup(rows)
		if err != nil {
			return nil, fmt.Errorf("scan direct warmup schedule: %w", err)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// UpdateDirectWarmupSchedule replaces the mutable fields of one schedule.
func (s *Store) UpdateDirectWarmupSchedule(ctx context.Context, projectID, scheduleID, scope, target string, startDate time.Time, initialCap, dailyIncrement, maxCap int, enabled bool) (DirectWarmupSchedule, error) {
	w, err := scanDirectWarmup(s.db.QueryRow(ctx, `
		UPDATE direct_warmup_schedules
		SET scope = $3, target = $4, start_date = $5, initial_cap = $6, daily_increment = $7, max_cap = $8, enabled = $9, updated_at = now()
		WHERE project_id = $1 AND id = $2
		RETURNING `+directWarmupColumns,
		projectID, scheduleID, scope, target, dateOnlyUTC(startDate), initialCap, dailyIncrement, maxCap, enabled))
	if errors.Is(err, pgx.ErrNoRows) {
		return DirectWarmupSchedule{}, ErrNotFound
	}
	if err != nil {
		if isUniqueViolation(err) {
			return DirectWarmupSchedule{}, ErrExists
		}
		return DirectWarmupSchedule{}, fmt.Errorf("update direct warmup schedule: %w", err)
	}
	return w, nil
}

func (s *Store) DeleteDirectWarmupSchedule(ctx context.Context, projectID, scheduleID string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM direct_warmup_schedules WHERE project_id = $1 AND id = $2`, projectID, scheduleID)
	if err != nil {
		return fmt.Errorf("delete direct warmup schedule: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DirectWarmupUsageForDay returns the per-schedule send counts for one UTC day.
func (s *Store) DirectWarmupUsageForDay(ctx context.Context, projectID string, day time.Time) (map[string]int, error) {
	rows, err := s.db.Query(ctx, `
		SELECT u.schedule_id, u.sent_count
		FROM direct_warmup_usage u
		JOIN direct_warmup_schedules s ON s.id = u.schedule_id
		WHERE s.project_id = $1 AND u.day = $2`, projectID, dateOnlyUTC(day))
	if err != nil {
		return nil, fmt.Errorf("list direct warmup usage: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var count int
		if err := rows.Scan(&id, &count); err != nil {
			return nil, err
		}
		out[id] = count
	}
	return out, rows.Err()
}

// ReserveDirectWarmup atomically reserves one daily slot for a direct send
// at at (UTC). ips are the worker's configured source-IP pool and domains are
// the lower-case recipient domains on the message. Every enabled schedule
// matching a recipient domain must have remaining cap; when any IP schedule
// matches the pool, one source IP schedule with remaining cap is chosen and
// returned (empty when no IP schedule applies). On refusal no counter moves
// and deferUntil is the next UTC midnight, so the caller keeps the message
// queued until the next UTC window.
func (s *Store) ReserveDirectWarmup(ctx context.Context, projectID string, ips, domains []string, at time.Time) (allowed bool, deferUntil time.Time, chosenIP string, err error) {
	day := dateOnlyUTC(at)
	next := day.AddDate(0, 0, 1)
	ipSet := map[string]bool{}
	for _, ip := range ips {
		if ip != "" {
			ipSet[ip] = true
		}
	}
	domainSet := map[string]bool{}
	for _, d := range domains {
		if d != "" {
			domainSet[d] = true
		}
	}
	if len(ipSet) == 0 && len(domainSet) == 0 {
		return true, time.Time{}, "", nil
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, time.Time{}, "", err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	rows, err := tx.Query(ctx, `SELECT `+directWarmupColumns+` FROM direct_warmup_schedules WHERE project_id = $1 AND enabled FOR UPDATE`, projectID)
	if err != nil {
		return false, time.Time{}, "", fmt.Errorf("read direct warmup schedules: %w", err)
	}
	var schedules []DirectWarmupSchedule
	for rows.Next() {
		w, err := scanDirectWarmup(rows)
		if err != nil {
			rows.Close()
			return false, time.Time{}, "", err
		}
		schedules = append(schedules, w)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, time.Time{}, "", err
	}
	var domainSchedules, ipSchedules []DirectWarmupSchedule
	for _, w := range schedules {
		switch w.Scope {
		case "domain":
			if domainSet[w.Target] {
				domainSchedules = append(domainSchedules, w)
			}
		case "ip":
			if ipSet[w.Target] {
				ipSchedules = append(ipSchedules, w)
			}
		}
	}
	if len(domainSchedules) == 0 && len(ipSchedules) == 0 {
		return true, time.Time{}, "", nil
	}
	ids := make([]string, 0, len(domainSchedules)+len(ipSchedules))
	for _, w := range domainSchedules {
		ids = append(ids, w.ID)
	}
	for _, w := range ipSchedules {
		ids = append(ids, w.ID)
	}
	used := map[string]int{}
	urows, err := tx.Query(ctx, `SELECT schedule_id, sent_count FROM direct_warmup_usage WHERE schedule_id = ANY($1::text[]) AND day = $2`, ids, day)
	if err != nil {
		return false, time.Time{}, "", fmt.Errorf("read direct warmup usage: %w", err)
	}
	for urows.Next() {
		var id string
		var count int
		if err := urows.Scan(&id, &count); err != nil {
			urows.Close()
			return false, time.Time{}, "", err
		}
		used[id] = count
	}
	urows.Close()
	if err := urows.Err(); err != nil {
		return false, time.Time{}, "", err
	}
	for _, w := range domainSchedules {
		if used[w.ID] >= DirectWarmupEffectiveCap(w, at) {
			return false, next, "", nil
		}
	}
	var chosen *DirectWarmupSchedule
	if len(ipSchedules) > 0 {
		for i := range ipSchedules {
			w := &ipSchedules[i]
			if used[w.ID] < DirectWarmupEffectiveCap(*w, at) {
				chosen = w
				break
			}
		}
		if chosen == nil {
			return false, next, "", nil
		}
		chosenIP = chosen.Target
	}
	consume := func(scheduleID string) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO direct_warmup_usage (schedule_id, day, sent_count) VALUES ($1, $2, 1)
			ON CONFLICT (schedule_id, day) DO UPDATE SET sent_count = direct_warmup_usage.sent_count + 1`, scheduleID, day)
		if err != nil {
			return fmt.Errorf("record direct warmup usage: %w", err)
		}
		return nil
	}
	for _, w := range domainSchedules {
		if err := consume(w.ID); err != nil {
			return false, time.Time{}, "", err
		}
	}
	if chosen != nil {
		if err := consume(chosen.ID); err != nil {
			return false, time.Time{}, "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, time.Time{}, "", fmt.Errorf("commit direct warmup reservation: %w", err)
	}
	return true, time.Time{}, chosenIP, nil
}
