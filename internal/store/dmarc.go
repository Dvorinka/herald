package store

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
)

// DmarcRecord is one <record> row of a DMARC aggregate report. SPF/DKIM are
// the report's alignment results for the row; DKIM reads "pass" when any
// DKIM signature in auth_results passed.
type DmarcRecord struct {
	Count        int64  `json:"count"`
	SourceIP     string `json:"source_ip"`
	EnvelopeFrom string `json:"envelope_from"`
	HeaderFrom   string `json:"header_from"`
	SPF          string `json:"spf"`
	DKIM         string `json:"dkim"`
	Disposition  string `json:"disposition"`
	Policy       string `json:"policy"`
}

// DmarcReport is one parsed rua report. Policy holds policy_published as
// reported (string values); Records is the report's rows as stored.
type DmarcReport struct {
	ID          string
	ProjectID   string
	InboundID   *string
	Domain      string
	OrgName     string
	ReportID    string
	PeriodStart time.Time
	PeriodEnd   time.Time
	Policy      map[string]string
	Records     []DmarcRecord
	CreatedAt   time.Time
}

// InsertDmarcReport stores one parsed report. The unique
// (project, org_name, report_id) key makes a re-ingested report (the same
// mail pushed twice, or the same report re-sent) a no-op: inserted=false
// and no error. The caller fills ProjectID/Domain/OrgName/ReportID; the
// row id is minted here.
func (s *Store) InsertDmarcReport(ctx context.Context, r DmarcReport) (bool, error) {
	records := r.Records
	if records == nil {
		records = []DmarcRecord{}
	}
	recJSON, err := json.Marshal(records)
	if err != nil {
		return false, fmt.Errorf("marshal dmarc records: %w", err)
	}
	policy := r.Policy
	if policy == nil {
		policy = map[string]string{}
	}
	polJSON, err := json.Marshal(policy)
	if err != nil {
		return false, fmt.Errorf("marshal dmarc policy: %w", err)
	}
	tag, err := s.db.Exec(ctx, `
		INSERT INTO dmarc_reports (id, project_id, inbound_id, domain, org_name, report_id, period_start, period_end, policy, records)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT DO NOTHING`,
		id.New("dmr"), r.ProjectID, r.InboundID, r.Domain, r.OrgName, r.ReportID,
		r.PeriodStart, r.PeriodEnd, polJSON, recJSON)
	if err != nil {
		return false, fmt.Errorf("insert dmarc report: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

const dmarcColumns = `id, project_id, inbound_id, domain, org_name, report_id, period_start, period_end, policy, records, created_at`

func scanDmarc(row pgx.Row) (DmarcReport, error) {
	var r DmarcReport
	var polRaw, recRaw []byte
	if err := row.Scan(&r.ID, &r.ProjectID, &r.InboundID, &r.Domain, &r.OrgName, &r.ReportID,
		&r.PeriodStart, &r.PeriodEnd, &polRaw, &recRaw, &r.CreatedAt); err != nil {
		return DmarcReport{}, err
	}
	r.Policy = map[string]string{}
	if len(polRaw) > 0 {
		if err := json.Unmarshal(polRaw, &r.Policy); err != nil {
			return DmarcReport{}, fmt.Errorf("dmarc policy json: %w", err)
		}
	}
	r.Records = []DmarcRecord{}
	if len(recRaw) > 0 {
		if err := json.Unmarshal(recRaw, &r.Records); err != nil {
			return DmarcReport{}, fmt.Errorf("dmarc records json: %w", err)
		}
	}
	return r, nil
}

// DmarcFilter narrows the report list. Domain is the exact policy domain
// (already lowercased by the handler); From/To bound the reporting period
// by overlap: period_end > From and period_start < To.
type DmarcFilter struct {
	Domain string
	From   *time.Time
	To     *time.Time
	Cursor string
	Limit  int
}

// ListDmarcReports pages newest first by id (ingest order), like the other
// lists: the cursor is the last id of the previous page.
func (s *Store) ListDmarcReports(ctx context.Context, projectID string, f DmarcFilter) ([]DmarcReport, string, error) {
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	where := "project_id = $1"
	args := []any{projectID}
	if f.Domain != "" {
		args = append(args, f.Domain)
		where += fmt.Sprintf(" AND domain = $%d", len(args))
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
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM dmarc_reports WHERE project_id = $1 AND id = $2)`, projectID, f.Cursor).Scan(&exists); err != nil {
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
		SELECT %s FROM dmarc_reports WHERE %s ORDER BY id DESC LIMIT $%d`, dmarcColumns, where, len(args))
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, "", fmt.Errorf("list dmarc reports: %w", err)
	}
	defer rows.Close()
	var out []DmarcReport
	for rows.Next() {
		r, err := scanDmarc(rows)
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
		out = []DmarcReport{}
	}
	return out, next, nil
}

// DmarcTotals is the record-weighted rollup of one report (or one domain
// over many reports): every field is a message count.
type DmarcTotals struct {
	Messages              int64
	SPFPass               int64
	DKIMPass              int64
	Aligned               int64
	DispositionNone       int64
	DispositionQuarantine int64
	DispositionReject     int64
}

// Add folds one record into the totals. A record aligns when its SPF or
// its DKIM result is pass — auth_results in a rua report already carry the
// alignment verdict, so no identifier comparison is needed (or possible:
// the report carries no aligned-domain field per record beyond the result).
func (t *DmarcTotals) Add(rec DmarcRecord) {
	t.Messages += rec.Count
	spfPass := strings.EqualFold(rec.SPF, "pass")
	dkimPass := strings.EqualFold(rec.DKIM, "pass")
	if spfPass {
		t.SPFPass += rec.Count
	}
	if dkimPass {
		t.DKIMPass += rec.Count
	}
	if spfPass || dkimPass {
		t.Aligned += rec.Count
	}
	switch strings.ToLower(rec.Disposition) {
	case "none":
		t.DispositionNone += rec.Count
	case "quarantine":
		t.DispositionQuarantine += rec.Count
	case "reject":
		t.DispositionReject += rec.Count
	}
}

// DmarcReportTotals rolls one report's records up.
func DmarcReportTotals(r DmarcReport) DmarcTotals {
	var t DmarcTotals
	for _, rec := range r.Records {
		t.Add(rec)
	}
	return t
}

// DmarcFailingSource is one unaligned source in a domain summary.
type DmarcFailingSource struct {
	SourceIP   string `json:"source_ip"`
	HeaderFrom string `json:"header_from"`
	Messages   int64  `json:"messages"`
}

// DmarcDomainSummary is one domain's window totals plus its worst sources.
type DmarcDomainSummary struct {
	Domain            string
	Reports           int
	Totals            DmarcTotals
	TopFailingSources []DmarcFailingSource
}

// DmarcSummaryWindow resolves a summary window: explicit From/To win,
// otherwise the named stats range (default 30d) ends at now, bucketed the
// same way as GET /v1/stats. It returns the bounds and the range name to
// report ("" when From/To bounded the window).
func DmarcSummaryWindow(rangeName string, from, to *time.Time, now time.Time) (time.Time, time.Time, string, error) {
	if from != nil || to != nil {
		start := now.UTC()
		if from != nil {
			start = *from
		}
		end := now.UTC()
		if to != nil {
			end = *to
		}
		return start, end, "", nil
	}
	if rangeName == "" {
		rangeName = "30d"
	}
	start, end, _, _, ok := statsWindow(rangeName, now)
	if !ok {
		return time.Time{}, time.Time{}, "", fmt.Errorf("unknown dmarc summary range %q", rangeName)
	}
	return start, end, rangeName, nil
}

// DmarcDomainSummaries aggregates the reports whose period overlaps
// [from, to) (optionally one domain), in Go over the stored record rows:
// reports are daily and few per domain, so a SQL JSONB aggregation would
// buy nothing. Domains come back sorted by name; each row's failing
// sources are unaligned messages grouped by (source_ip, header_from),
// most first, capped at three.
func (s *Store) DmarcDomainSummaries(ctx context.Context, projectID, domain string, from, to time.Time) ([]DmarcDomainSummary, error) {
	where := "project_id = $1 AND period_start < $3 AND period_end > $2"
	args := []any{projectID, from, to}
	if domain != "" {
		args = append(args, domain)
		where += fmt.Sprintf(" AND domain = $%d", len(args))
	}
	rows, err := s.db.Query(ctx, fmt.Sprintf(`SELECT %s FROM dmarc_reports WHERE %s`, dmarcColumns, where), args...)
	if err != nil {
		return nil, fmt.Errorf("read dmarc reports for summary: %w", err)
	}
	defer rows.Close()

	type failingKey struct{ ip, headerFrom string }
	byDomain := map[string]*DmarcDomainSummary{}
	failing := map[string]map[failingKey]int64{}
	for rows.Next() {
		r, err := scanDmarc(rows)
		if err != nil {
			return nil, err
		}
		d, ok := byDomain[r.Domain]
		if !ok {
			d = &DmarcDomainSummary{Domain: r.Domain}
			byDomain[r.Domain] = d
			failing[r.Domain] = map[failingKey]int64{}
		}
		d.Reports++
		for _, rec := range r.Records {
			d.Totals.Add(rec)
			if !strings.EqualFold(rec.SPF, "pass") && !strings.EqualFold(rec.DKIM, "pass") {
				failing[r.Domain][failingKey{rec.SourceIP, rec.HeaderFrom}] += rec.Count
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]DmarcDomainSummary, 0, len(byDomain))
	for domain, d := range byDomain {
		sources := make([]DmarcFailingSource, 0, len(failing[domain]))
		for k, n := range failing[domain] {
			sources = append(sources, DmarcFailingSource{SourceIP: k.ip, HeaderFrom: k.headerFrom, Messages: n})
		}
		sort.Slice(sources, func(i, j int) bool {
			if sources[i].Messages != sources[j].Messages {
				return sources[i].Messages > sources[j].Messages
			}
			if sources[i].SourceIP != sources[j].SourceIP {
				return sources[i].SourceIP < sources[j].SourceIP
			}
			return sources[i].HeaderFrom < sources[j].HeaderFrom
		})
		if len(sources) > 3 {
			sources = sources[:3]
		}
		d.TopFailingSources = sources
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Domain < out[j].Domain })
	return out, nil
}
