package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
)

// TlsrptFailure is one entry of a TLS-RPT policy's failures array (RFC 8460
// §5.2). Port and AdditionalInfoURI are nil when the reporter omitted them.
type TlsrptFailure struct {
	SendingMTAIP      string  `json:"sending_mta_ip"`
	ReceivingMTAIP    string  `json:"receiving_mta_ip"`
	MXHost            string  `json:"mx_host"`
	ReceivingMXPort   *int    `json:"receiving_mx_port"`
	ResultType        string  `json:"result_type"`
	AdditionalInfoURI *string `json:"additional_info_uri"`
}

// TlsrptReport is one parsed policy entry of a TLS-RPT report file. A file
// can carry several policies; each becomes its own row sharing org, report
// id and period. ReportID is always set by the parser (period-synthesized
// when the file omits report-id), so the unique key below always dedupes.
type TlsrptReport struct {
	ID           string
	ProjectID    string
	InboundID    *string
	PolicyDomain string
	OrgName      string
	ReportID     string
	PeriodStart  time.Time
	PeriodEnd    time.Time
	PolicyString []string
	Failures     []TlsrptFailure
	CreatedAt    time.Time
}

// FailureCountsByResultType counts the report's failures per result type.
func (r TlsrptReport) FailureCountsByResultType() map[string]int {
	out := map[string]int{}
	for _, f := range r.Failures {
		out[f.ResultType]++
	}
	return out
}

// InsertTlsrptReport stores one parsed policy entry. The unique
// (project, org_name, report_id, policy_domain) key makes a re-ingested
// report (the same mail pushed twice, or the same report re-sent) a no-op:
// inserted=false and no error. The caller fills ProjectID and InboundID;
// the row id is minted here.
func (s *Store) InsertTlsrptReport(ctx context.Context, r TlsrptReport) (bool, error) {
	failures := r.Failures
	if failures == nil {
		failures = []TlsrptFailure{}
	}
	failJSON, err := json.Marshal(failures)
	if err != nil {
		return false, fmt.Errorf("marshal tlsrpt failures: %w", err)
	}
	policyString := r.PolicyString
	if policyString == nil {
		policyString = []string{}
	}
	polJSON, err := json.Marshal(policyString)
	if err != nil {
		return false, fmt.Errorf("marshal tlsrpt policy-string: %w", err)
	}
	tag, err := s.db.Exec(ctx, `
		INSERT INTO tlsrpt_reports (id, project_id, inbound_id, policy_domain, org_name, report_id, period_start, period_end, policy_string, failures)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT DO NOTHING`,
		id.New("tlr"), r.ProjectID, r.InboundID, r.PolicyDomain, r.OrgName, r.ReportID,
		r.PeriodStart, r.PeriodEnd, polJSON, failJSON)
	if err != nil {
		return false, fmt.Errorf("insert tlsrpt report: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

const tlsrptColumns = `id, project_id, inbound_id, policy_domain, org_name, report_id, period_start, period_end, policy_string, failures, created_at`

func scanTlsrpt(row pgx.Row) (TlsrptReport, error) {
	var r TlsrptReport
	var polRaw, failRaw []byte
	if err := row.Scan(&r.ID, &r.ProjectID, &r.InboundID, &r.PolicyDomain, &r.OrgName, &r.ReportID,
		&r.PeriodStart, &r.PeriodEnd, &polRaw, &failRaw, &r.CreatedAt); err != nil {
		return TlsrptReport{}, err
	}
	r.PolicyString = []string{}
	if len(polRaw) > 0 {
		if err := json.Unmarshal(polRaw, &r.PolicyString); err != nil {
			return TlsrptReport{}, fmt.Errorf("tlsrpt policy-string json: %w", err)
		}
		if r.PolicyString == nil {
			r.PolicyString = []string{}
		}
	}
	r.Failures = []TlsrptFailure{}
	if len(failRaw) > 0 {
		if err := json.Unmarshal(failRaw, &r.Failures); err != nil {
			return TlsrptReport{}, fmt.Errorf("tlsrpt failures json: %w", err)
		}
		if r.Failures == nil {
			r.Failures = []TlsrptFailure{}
		}
	}
	return r, nil
}

// TlsrptFilter narrows the report list. Domain is the exact policy domain
// (already lowercased by the handler); From/To bound the reporting period
// by overlap: period_end > From and period_start < To.
type TlsrptFilter struct {
	Domain string
	From   *time.Time
	To     *time.Time
	Cursor string
	Limit  int
}

// ListTlsrptReports pages newest first by id (ingest order), like the other
// lists: the cursor is the last id of the previous page.
func (s *Store) ListTlsrptReports(ctx context.Context, projectID string, f TlsrptFilter) ([]TlsrptReport, string, error) {
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	where := "project_id = $1"
	args := []any{projectID}
	if f.Domain != "" {
		args = append(args, f.Domain)
		where += fmt.Sprintf(" AND policy_domain = $%d", len(args))
	}
	if f.From != nil {
		args = append(args, *f.From)
		where += fmt.Sprintf(" AND period_end > $%d", len(args))
	}
	if f.To != nil {
		args = append(args, *f.To)
		where += fmt.Sprintf(" AND period_start < $%d", len(args))
	}
	if f.Cursor != "" {
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tlsrpt_reports WHERE project_id = $1 AND id = $2)`, projectID, f.Cursor).Scan(&exists); err != nil {
			return nil, "", err
		}
		if !exists {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, f.Cursor)
		where += fmt.Sprintf(" AND id < $%d", len(args))
	}
	args = append(args, limit+1)
	query := fmt.Sprintf(`
		SELECT %s FROM tlsrpt_reports WHERE %s ORDER BY id DESC LIMIT $%d`, tlsrptColumns, where, len(args))
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, "", fmt.Errorf("list tlsrpt reports: %w", err)
	}
	defer rows.Close()
	var out []TlsrptReport
	for rows.Next() {
		r, err := scanTlsrpt(rows)
		if err != nil {
			return nil, "", err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		next = out[limit-1].ID
		out = out[:limit]
	}
	if out == nil {
		out = []TlsrptReport{}
	}
	return out, next, nil
}

// ValidMtaStsMode reports whether mode is a storable MTA-STS hosting switch.
func ValidMtaStsMode(mode string) bool {
	switch strings.TrimSpace(mode) {
	case "off", "testing", "enforce":
		return true
	}
	return false
}
