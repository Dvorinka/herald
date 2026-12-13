package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
)

// DomainHealthCheck is one snapshot of a domain's health after a daily
// check run: the effective DNS-drift flag and required-record count, how
// many records the DNS lookup actually found (nil when that lookup failed
// this run, so the previous drift state was carried forward), and the
// blocklist zones the domain was listed on.
type DomainHealthCheck struct {
	ID              string
	ProjectID       string
	DomainID        string
	CheckedAt       time.Time
	DNSDrift        bool
	RecordsFound    *int
	RecordsRequired int
	Blocklisted     []string
}

// RecordDomainHealthCheck appends one history snapshot. The caller fills
// every field except ID, which is minted here.
func (s *Store) RecordDomainHealthCheck(ctx context.Context, c DomainHealthCheck) (DomainHealthCheck, error) {
	c.ID = id.New("dhc")
	if c.Blocklisted == nil {
		c.Blocklisted = []string{}
	}
	if _, err := s.db.Exec(ctx, `
		INSERT INTO domain_health_checks (id, project_id, domain_id, checked_at, dns_drift, records_found, records_required, blocklisted)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		c.ID, c.ProjectID, c.DomainID, c.CheckedAt, c.DNSDrift, c.RecordsFound, c.RecordsRequired, c.Blocklisted,
	); err != nil {
		return DomainHealthCheck{}, fmt.Errorf("record domain health check: %w", err)
	}
	return c, nil
}

const domainHealthCheckColumns = `id, project_id, domain_id, checked_at, dns_drift, records_found, records_required, blocklisted`

func scanDomainHealthCheck(row pgx.Row) (DomainHealthCheck, error) {
	var c DomainHealthCheck
	err := row.Scan(&c.ID, &c.ProjectID, &c.DomainID, &c.CheckedAt, &c.DNSDrift, &c.RecordsFound, &c.RecordsRequired, &c.Blocklisted)
	if err == nil && c.Blocklisted == nil {
		c.Blocklisted = []string{}
	}
	return c, err
}

// ListDomainHealthChecks pages one domain's snapshots newest first by
// checked_at (id breaks ties), following the other lists: the cursor
// is the last id of the previous page and must name a snapshot of this
// domain in this project. Ordering by id alone would be wrong here:
// ids are minted at insert time, so snapshots inserted in the same
// millisecond (backfill, tests, a catch-up run) sort by random suffix
// instead of by when the check actually ran.
func (s *Store) ListDomainHealthChecks(ctx context.Context, projectID, domainID, cursor string, limit int) ([]DomainHealthCheck, string, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	where := "project_id = $1 AND domain_id = $2"
	args := []any{projectID, domainID}
	if cursor != "" {
		var cursorAt time.Time
		err := s.db.QueryRow(ctx, `SELECT checked_at FROM domain_health_checks WHERE project_id = $1 AND domain_id = $2 AND id = $3`, projectID, domainID, cursor).Scan(&cursorAt)
		if err == pgx.ErrNoRows {
			return nil, "", ErrInvalidCursor
		}
		if err != nil {
			return nil, "", err
		}
		args = append(args, cursorAt, cursor)
		where += fmt.Sprintf(" AND (checked_at, id) < ($%d, $%d)", len(args)-1, len(args))
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(ctx, `SELECT `+domainHealthCheckColumns+` FROM domain_health_checks WHERE `+where+`
		ORDER BY checked_at DESC, id DESC LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, "", fmt.Errorf("list domain health checks: %w", err)
	}
	defer rows.Close()
	var out []DomainHealthCheck
	for rows.Next() {
		c, err := scanDomainHealthCheck(rows)
		if err != nil {
			return nil, "", fmt.Errorf("scan domain health check: %w", err)
		}
		out = append(out, c)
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
