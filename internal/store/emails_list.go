package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

type EmailFilter struct {
	Mode     string
	Status   string
	Q        string
	TagKey   string
	TagValue string
	To       string
	From     string
	Domain   string
	Provider string
	APIKeyID string
	Subject  string
	ID       string
	After    *time.Time
	Before   *time.Time
	Cursor   string
	// BeforeCursor pages backwards: the page immediately newer than this
	// email id (ids are time-sorted), returned newest first. Callers must
	// not combine it with Cursor.
	BeforeCursor string
	Limit        int
}

// senderMailbox extracts the mailbox from a stored From value, which keeps
// the sender exactly as sent ("Acme Billing <billing@mail.acme.test>" or a
// bare address). The angle form is anchored at the end so a display name
// containing "<...>" text cannot win over the real address.
const senderMailbox = `coalesce(nullif(substring(sender from '<([^<>]+)>[[:space:]]*$'), ''), sender)`

// likeContains builds a substring ILIKE pattern with wildcards escaped, so a
// pasted provider id or Message-ID containing % or _ matches literally.
func likeContains(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(s) + "%"
}

func emailMode(mode string) string {
	if mode != "test" {
		return "live"
	}
	return "test"
}

// emailStatuses lists every status the emails CHECK constraint allows (the
// test-mode migration widened it last). CountEmailsByStatus probes one
// capped count per entry on the unfiltered path; a migration that adds a
// status must add it here too.
var emailStatuses = []string{
	"scheduled", "queued", "sending", "sent", "delayed", "delivered",
	"bounced", "complained", "failed", "suppressed", "canceled", "test",
}

// qFallsBackToScan reports whether q cannot use the trigram candidate
// UNION and must keep the legacy per-row predicate: fewer than three
// characters extract no trigram, and a quote, backslash or control
// character is escaped in the JSON text the tags prefilter searches, so a
// tag value containing q would not be a substring of it. The legacy
// predicate is exact for every q; it is only slower.
func qFallsBackToScan(q string) bool {
	if len([]rune(q)) < 3 {
		return true
	}
	for _, r := range q {
		if r == '"' || r == '\\' || r < 0x20 {
			return true
		}
	}
	return false
}

const (
	// emailSearchSampleMinRows is the estimated table size below which the q
	// path keeps the exact ordered scan: small projects do not need a
	// sample-driven trigram prefilter.
	emailSearchSampleMinRows = 5000
	// emailSearchSampleTarget is roughly how many rows the TABLESAMPLE
	// refresh reads. Sample rows are cached per project/mode for
	// emailSearchSampleTTL and only choose an access path; exact ILIKE
	// predicates still decide every result.
	emailSearchSampleTarget = 4000
	// emailSearchSampleMinRowsRead skips the prefilter when sampling a
	// large shared table returned too few rows for this project to estimate
	// selectivity reliably.
	emailSearchSampleMinRowsRead = 100
	// emailSearchSampleMaxCandidates bounds the estimated prefilter
	// candidate set (rows matching the chosen window's trigrams in any
	// searched field). Denser q values keep the ordered legacy scan, which
	// finds a page near the newest rows quickly; sparse ones use the
	// index-backed prefilter.
	emailSearchSampleMaxCandidates = 50000
	emailSearchSampleTTL           = 30 * time.Second
	emailSearchSampleCacheCap      = 16
)

// emailSearchSample is a cached random row sample used only to pick which
// substring window of q drives the trigram prefilter. Each row keeps its
// searched values as separate lowercased fields, mirroring the separate
// trigram indexes (sender, subject, provider_message_id, id, tags text and
// each recipient address).
type emailSearchSample struct {
	rows []emailSearchSampleRow
	at   time.Time
}

type emailSearchSampleRow struct {
	fields []string
}

// emailQPlan is the chosen access path for a q filter. An empty window is
// the legacy exact predicate with an ordered PK walk; a non-empty window
// adds a trigram-indexed candidate prefilter built from that substring of q
// (and still rechecks the exact q predicate).
type emailQPlan struct {
	window string
}

// emailQPlan picks the access path for q. For large tables it samples rows
// and picks the 3-to-8-rune window of q whose trigrams yield the smallest
// estimated candidate set across the searched fields. Every window is a
// substring of q, so its trigrams are present in every row the exact q
// predicate matches: the prefilter is a superset and never changes results.
// When even the best window is dense (or no sample is available), it keeps
// the legacy ordered scan, which is fast for dense matches because it finds
// results near the newest ids.
func (s *Store) emailQPlan(ctx context.Context, projectID, mode, q string) emailQPlan {
	if q == "" || qFallsBackToScan(q) {
		return emailQPlan{}
	}
	var reltuples float64
	if err := s.db.QueryRow(ctx, `SELECT reltuples FROM pg_class WHERE oid = 'emails'::regclass`).Scan(&reltuples); err != nil {
		return emailQPlan{}
	}
	if reltuples < emailSearchSampleMinRows {
		return emailQPlan{}
	}
	sample := s.emailSearchSample(ctx, projectID, mode, reltuples)
	if len(sample.rows) < emailSearchSampleMinRowsRead {
		return emailQPlan{}
	}
	runes := []rune(q)
	evalRows := sample.rows
	if len(runes) > 32 && len(evalRows) > 1000 {
		// Long q values have many candidate windows; a 1,000-row
		// subset still separates rare windows (the max-candidate cut
		// corresponds to a handful of sample hits) without paying a
		// quadratic sample scan on the dashboard request.
		evalRows = evalRows[:1000]
	}
	bestWindow := ""
	bestCount := -1
search:
	for length := 3; length <= 8 && length <= len(runes); length++ {
		for i := 0; i+length <= len(runes); i++ {
			window := string(runes[i : i+length])
			count := emailSampleCandidateCount(evalRows, window)
			if bestCount < 0 || count < bestCount {
				bestCount = count
				bestWindow = window
				if count == 0 {
					break search
				}
			}
		}
	}
	if bestCount < 0 {
		return emailQPlan{}
	}
	estimate := float64(bestCount) / float64(len(evalRows)) * reltuples
	if estimate > emailSearchSampleMaxCandidates {
		return emailQPlan{}
	}
	return emailQPlan{window: bestWindow}
}

// emailSampleCandidateCount estimates how many rows the trigram indexes
// would return for a window pattern: a row matches when one of its searched
// fields contains every distinct 3-rune trigram of the window (Postgres
// rechecks the full ILIKE window after the bitmap heap fetch, so the
// prefilter's heap work tracks the trigram intersection, not just the exact
// substring count).
func emailSampleCandidateCount(rows []emailSearchSampleRow, window string) int {
	runes := []rune(strings.ToLower(window))
	if len(runes) < 3 {
		return len(rows)
	}
	seen := make(map[string]bool, len(runes)-2)
	trigrams := make([]string, 0, len(runes)-2)
	for i := 0; i+3 <= len(runes); i++ {
		t := string(runes[i : i+3])
		if !seen[t] {
			seen[t] = true
			trigrams = append(trigrams, t)
		}
	}
	count := 0
	for _, row := range rows {
		matched := false
		for _, field := range row.fields {
			all := true
			for _, t := range trigrams {
				if !strings.Contains(field, t) {
					all = false
					break
				}
			}
			if all {
				matched = true
				break
			}
		}
		if matched {
			count++
		}
	}
	return count
}

// emailSearchSample returns the cached per-project/mode row sample,
// refreshing it with a page-based TABLESAMPLE when stale. Only the access
// path depends on it; query correctness never does.
func (s *Store) emailSearchSample(ctx context.Context, projectID, mode string, reltuples float64) emailSearchSample {
	key := projectID + "\x00" + mode
	s.searchMu.Lock()
	if entry, ok := s.searchSamples[key]; ok && time.Since(entry.at) < emailSearchSampleTTL {
		s.searchMu.Unlock()
		return entry
	}
	s.searchMu.Unlock()

	pct := emailSearchSampleTarget / reltuples * 100
	if pct < 0.01 {
		pct = 0.01
	}
	if pct > 100 {
		pct = 100
	}
	query := fmt.Sprintf(`
		SELECT concat_ws(E'\x1f',
			coalesce(e.sender, ''), coalesce(e.subject, ''), coalesce(e.provider_message_id, ''),
			e.id, e.tags::text,
			coalesce((SELECT string_agg(r.address, E'\x1f') FROM email_recipients r WHERE r.email_id = e.id), ''))
		FROM emails e TABLESAMPLE SYSTEM (%s)
		WHERE e.project_id = $1 AND e.mode = $2
		LIMIT %d`, strconv.FormatFloat(pct, 'f', -1, 64), emailSearchSampleTarget)
	rows, err := s.db.Query(ctx, query, projectID, mode)
	if err != nil {
		return emailSearchSample{}
	}
	defer rows.Close()
	var sampled []emailSearchSampleRow
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			continue
		}
		parts := strings.Split(text, "\x1f")
		fields := make([]string, 0, len(parts))
		for _, part := range parts {
			if part == "" {
				continue
			}
			fields = append(fields, strings.ToLower(part))
		}
		sampled = append(sampled, emailSearchSampleRow{fields: fields})
	}
	if rows.Err() != nil || len(sampled) == 0 {
		return emailSearchSample{}
	}
	entry := emailSearchSample{rows: sampled, at: time.Now()}
	s.searchMu.Lock()
	if s.searchSamples == nil {
		s.searchSamples = make(map[string]emailSearchSample)
	}
	if len(s.searchSamples) >= emailSearchSampleCacheCap {
		for k, v := range s.searchSamples {
			if time.Since(v.at) >= emailSearchSampleTTL {
				delete(s.searchSamples, k)
			}
		}
		if len(s.searchSamples) >= emailSearchSampleCacheCap {
			var oldestKey string
			var oldest time.Time
			for k, v := range s.searchSamples {
				if oldestKey == "" || v.at.Before(oldest) {
					oldestKey, oldest = k, v.at
				}
			}
			delete(s.searchSamples, oldestKey)
		}
	}
	s.searchSamples[key] = entry
	s.searchMu.Unlock()
	return entry
}

// CancelScheduledEmail moves a scheduled email to canceled in one transaction,
// locking the row so a worker claim racing the cancel either wins first (then
// this returns ErrNotCancellable) or sees canceled and never claims it.
func (s *Store) CancelScheduledEmail(ctx context.Context, projectID, emailID string, actor EventActor) (Email, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Email{}, err
	}
	defer tx.Rollback(ctx)
	e, err := s.scanEmail(tx.QueryRow(ctx, `SELECT `+emailColumns+` FROM emails WHERE project_id = $1 AND id = $2 FOR UPDATE`, projectID, emailID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Email{}, ErrNotFound
	}
	if err != nil {
		return Email{}, err
	}
	if e.Status != "scheduled" {
		return Email{}, ErrNotCancellable
	}
	if _, err := tx.Exec(ctx, `UPDATE emails SET status = 'canceled', updated_at = now() WHERE id = $1`, e.ID); err != nil {
		return Email{}, err
	}
	evData := map[string]any{"detail": "Canceled by the API before its scheduled time", "message_id": e.MessageID}
	if len(e.Tags) > 0 {
		evData["tags"] = e.Tags
	}
	ev, err := insertEventActorTx(ctx, tx, projectID, "email.canceled", "email", e.ID, evData, actor)
	if err != nil {
		return Email{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE emails SET last_event_at = $2 WHERE id = $1`, e.ID, ev.CreatedAt); err != nil {
		return Email{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Email{}, err
	}
	e.Status = "canceled"
	e.LastEventAt = &ev.CreatedAt
	e.Recipients, err = s.emailRecipients(ctx, e.ID)
	return e, err
}

// RescheduleEmail moves a still-scheduled email to a new send time in one
// transaction, locking the row so a worker claim racing the update either wins
// first (then this returns ErrNotCancellable) or sees the new time.
func (s *Store) RescheduleEmail(ctx context.Context, projectID, emailID string, scheduledAt time.Time, actor EventActor) (Email, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Email{}, err
	}
	defer tx.Rollback(ctx)
	e, err := s.scanEmail(tx.QueryRow(ctx, `SELECT `+emailColumns+` FROM emails WHERE project_id = $1 AND id = $2 FOR UPDATE`, projectID, emailID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Email{}, ErrNotFound
	}
	if err != nil {
		return Email{}, err
	}
	if e.Status != "scheduled" {
		return Email{}, ErrNotCancellable
	}
	at := scheduledAt.UTC()
	if _, err := tx.Exec(ctx, `UPDATE emails SET scheduled_at = $2, updated_at = now() WHERE id = $1`, e.ID, at); err != nil {
		return Email{}, err
	}
	ev, err := insertEventActorTx(ctx, tx, projectID, "email.scheduled", "email", e.ID, map[string]any{
		"detail":       "Rescheduled by the API",
		"scheduled_at": at.Format(time.RFC3339Nano),
		"message_id":   e.MessageID,
	}, actor)
	if err != nil {
		return Email{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE emails SET last_event_at = $2 WHERE id = $1`, e.ID, ev.CreatedAt); err != nil {
		return Email{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Email{}, err
	}
	e.ScheduledAt = &at
	e.LastEventAt = &ev.CreatedAt
	e.Recipients, err = s.emailRecipients(ctx, e.ID)
	return e, err
}

// StatusCountCap caps the per-status facet counts: a count at the cap means
// "10,000 or more", so clients never need an exact full-table count.
const StatusCountCap = 10001

// emailListWhere builds the shared list filter clause. Cursor and limit are
// list-only concerns handled by ListEmails; includeStatus=false serves the
// facet counts, which respect every filter except status. plan.window adds
// the trigram-indexed candidate prefilter built from a selective substring
// of q (see emailQPlan); the exact q predicate is always present too, so
// the prefilter only narrows the index candidates and never changes which
// rows match. Both shapes reference $1/$2 because project and mode are
// always the first two args.
func emailListWhere(projectID string, filter EmailFilter, includeStatus bool, plan emailQPlan) (string, []any) {
	args := []any{projectID}
	where := "project_id = $1"
	args = append(args, emailMode(filter.Mode))
	where += fmt.Sprintf(" AND mode = $%d", len(args))
	if includeStatus && filter.Status != "" {
		args = append(args, filter.Status)
		where += fmt.Sprintf(" AND status = $%d", len(args))
	}
	if filter.TagKey != "" {
		args = append(args, filter.TagKey, filter.TagValue)
		where += fmt.Sprintf(" AND tags ->> $%d::text = $%d::text", len(args)-1, len(args))
	}
	if filter.To != "" {
		args = append(args, filter.To)
		where += fmt.Sprintf(` AND EXISTS (
			SELECT 1 FROM email_recipients r WHERE r.email_id = emails.id AND r.kind = 'to' AND lower(r.address) = lower($%d::text)
		)`, len(args))
	}
	if filter.From != "" {
		args = append(args, filter.From)
		where += fmt.Sprintf(" AND lower(%s) = lower($%d::text)", senderMailbox, len(args))
	}
	if filter.Domain != "" {
		args = append(args, filter.Domain)
		where += fmt.Sprintf(" AND lower(substring(%s from '@([^@]+)$')) = lower($%d::text)", senderMailbox, len(args))
	}
	if filter.Provider != "" {
		args = append(args, filter.Provider)
		where += fmt.Sprintf(" AND lower(provider) = lower($%d::text)", len(args))
	}
	if filter.APIKeyID != "" {
		args = append(args, filter.APIKeyID)
		where += fmt.Sprintf(" AND api_key_id = $%d", len(args))
	}
	if filter.Subject != "" {
		args = append(args, "%"+filter.Subject+"%")
		where += fmt.Sprintf(" AND subject ILIKE $%d", len(args))
	}
	if filter.ID != "" {
		args = append(args, filter.ID)
		where += fmt.Sprintf(" AND id = $%d", len(args))
	}
	if filter.After != nil {
		args = append(args, *filter.After)
		where += fmt.Sprintf(" AND created_at >= $%d", len(args))
	}
	if filter.Before != nil {
		args = append(args, *filter.Before)
		where += fmt.Sprintf(" AND created_at < $%d", len(args))
	}
	if filter.Q != "" {
		pattern := likeContains(filter.Q)
		trimmedQ := strings.TrimSpace(filter.Q)
		bracketQ := trimmedQ
		if strings.Contains(trimmedQ, "@") && !strings.HasPrefix(trimmedQ, "<") {
			bracketQ = "<" + strings.Trim(trimmedQ, "<>") + ">"
		}
		if plan.window != "" {
			// The sampled window is a substring of q, so every row the
			// exact q predicate matches contains the window in the same
			// field. Push both the window and the exact field predicate
			// into each trigram-indexed branch: the window narrows the
			// index candidates and the branch's own exact check decides
			// membership, so no per-candidate cross-field OR with tag
			// and recipient subplans is needed. UNION dedupes rows that
			// match more than one field.
			args = append(args, pattern, likeContains(plan.window))
			n, w := len(args)-1, len(args)
			branches := []string{
				fmt.Sprintf("SELECT id FROM emails WHERE project_id = $1 AND mode = $2 AND sender ILIKE $%d AND sender ILIKE $%d", w, n),
				fmt.Sprintf("SELECT id FROM emails WHERE project_id = $1 AND mode = $2 AND subject ILIKE $%d AND subject ILIKE $%d", w, n),
				fmt.Sprintf("SELECT id FROM emails WHERE project_id = $1 AND mode = $2 AND provider_message_id ILIKE $%d AND provider_message_id ILIKE $%d", w, n),
			}
			if strings.Contains(trimmedQ, "@") {
				args = append(args, trimmedQ, bracketQ)
				mq1, mq2 := len(args)-1, len(args)
				branches = append(branches, fmt.Sprintf("SELECT id FROM emails WHERE project_id = $1 AND mode = $2 AND (message_id = $%d OR message_id = $%d)", mq1, mq2))
			}
			if utf8.RuneCountInString(pattern) > 6 {
				branches = append(branches, fmt.Sprintf("SELECT id FROM emails WHERE project_id = $1 AND mode = $2 AND id ILIKE $%d AND id ILIKE $%d", w, n))
			}
			branches = append(branches,
				fmt.Sprintf(`SELECT id FROM emails WHERE project_id = $1 AND mode = $2 AND tags::text ILIKE $%d AND EXISTS (
					SELECT 1 FROM jsonb_each_text(emails.tags) kv WHERE kv.value ILIKE $%d
				)`, w, n),
				fmt.Sprintf("SELECT r.email_id FROM email_recipients r JOIN emails e3 ON e3.id = r.email_id WHERE e3.project_id = $1 AND e3.mode = $2 AND r.address ILIKE $%d AND r.address ILIKE $%d", w, n),
			)
			where += fmt.Sprintf(" AND id IN (%s)", strings.Join(branches, " UNION "))
		} else {
			args = append(args, pattern)
			n := len(args)
			midMatch := ""
			if strings.Contains(trimmedQ, "@") {
				args = append(args, trimmedQ, bracketQ)
				mq1, mq2 := len(args)-1, len(args)
				midMatch = fmt.Sprintf(" OR message_id = $%d OR message_id = $%d", mq1, mq2)
			}
			where += fmt.Sprintf(` AND (sender ILIKE $%d OR subject ILIKE $%d OR provider_message_id ILIKE $%d%s OR (length($%d) > 6 AND id ILIKE $%d) OR EXISTS (
				SELECT 1 FROM jsonb_each_text(emails.tags) kv WHERE kv.value ILIKE $%d
			) OR EXISTS (
				SELECT 1 FROM email_recipients r WHERE r.email_id = emails.id AND r.address ILIKE $%d
			))`, n, n, n, midMatch, n, n, n, n)
		}
	}
	return where, args
}

// CountEmailsByStatus counts emails per status under the same filters as
// ListEmails except status, cursor and limit. Counts cap at StatusCountCap.
func (s *Store) CountEmailsByStatus(ctx context.Context, projectID string, filter EmailFilter) (map[string]int, error) {
	if filter.Q == "" && filter.TagKey == "" && filter.To == "" && filter.From == "" &&
		filter.Domain == "" && filter.Provider == "" && filter.Subject == "" && filter.ID == "" &&
		filter.After == nil && filter.Before == nil {
		// The common dashboard shape (first page, deep cursor, status
		// toggle): one capped index-only probe per status over the
		// covering (project_id, mode, status) index. Each probe stops
		// at the cap, so the whole facet costs O(statuses x cap) index
		// tuples at any table size instead of one linear scan. With
		// any other filter the grouped query below keeps the planner
		// free to use the filter's own access path.
		return s.countEmailsByStatusCapped(ctx, projectID, emailMode(filter.Mode))
	}
	plan := emailQPlan{}
	if filter.Q != "" {
		plan = s.emailQPlan(ctx, projectID, emailMode(filter.Mode), filter.Q)
	}
	if plan.window != "" {
		// The window prefilter bounds the candidate set to a small
		// multiple of the estimated selectivity: count it once,
		// materialized, instead of re-evaluating the prefilter and
		// exact predicate inside each of the per-status probes below.
		// Counts stay exact and clamp to the same StatusCountCap
		// semantics via LEAST.
		where, args := emailListWhere(projectID, filter, false, plan)
		rows, err := s.db.Query(ctx, fmt.Sprintf(
			`WITH cand AS MATERIALIZED (SELECT status FROM emails WHERE %s) SELECT status, LEAST(COUNT(*), %d) FROM cand GROUP BY status`, where, StatusCountCap), args...)
		if err != nil {
			return nil, fmt.Errorf("count emails by status: %w", err)
		}
		defer rows.Close()
		out := map[string]int{}
		for rows.Next() {
			var status string
			var count int64
			if err := rows.Scan(&status, &count); err != nil {
				return nil, fmt.Errorf("scan email status count: %w", err)
			}
			if count > 0 {
				out[status] = int(count)
			}
		}
		return out, rows.Err()
	}
	where, args := emailListWhere(projectID, filter, false, plan)
	// One capped probe per status, the cap inside each branch, instead of
	// a GROUP BY that counts every matching row just to clamp it: a
	// status whose filtered set runs past the cap stops at the cap
	// (StatusCountCap means "that many or more", exactly as the old
	// LEAST(COUNT(*), cap) reported), and zero-count statuses stay
	// omitted, matching GROUP BY.
	branches := make([]string, 0, len(emailStatuses))
	for _, status := range emailStatuses {
		args = append(args, status)
		branches = append(branches, fmt.Sprintf(
			"SELECT $%d::text AS status, count(*) AS count FROM (SELECT 1 FROM emails WHERE %s AND status = $%d LIMIT %d) capped",
			len(args), where, len(args), StatusCountCap))
	}
	rows, err := s.db.Query(ctx, strings.Join(branches, "\nUNION ALL "), args...)
	if err != nil {
		return nil, fmt.Errorf("count emails by status: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var status string
		var count int64
		if err := rows.Scan(&status, &count); err != nil {
			return nil, fmt.Errorf("scan email status count: %w", err)
		}
		if count > 0 {
			out[status] = int(count)
		}
	}
	return out, rows.Err()
}

// countEmailsByStatusCapped is the unfiltered facet: one capped count per
// status (emailStatuses), each stopping at StatusCountCap rows through the
// covering index. Zero-count statuses are omitted, matching GROUP BY.
func (s *Store) countEmailsByStatusCapped(ctx context.Context, projectID, mode string) (map[string]int, error) {
	args := []any{projectID, mode}
	var sb strings.Builder
	for i, status := range emailStatuses {
		args = append(args, status)
		if i > 0 {
			sb.WriteString("\nUNION ALL ")
		}
		fmt.Fprintf(&sb, "SELECT $%d::text AS status, count(*) AS count FROM (SELECT 1 FROM emails WHERE project_id = $1 AND mode = $2 AND status = $%d LIMIT %d) capped", len(args), len(args), StatusCountCap)
	}
	rows, err := s.db.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("count emails by status: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var status string
		var count int64
		if err := rows.Scan(&status, &count); err != nil {
			return nil, fmt.Errorf("scan email status count: %w", err)
		}
		if count > 0 {
			out[status] = int(count)
		}
	}
	return out, rows.Err()
}

// ListEmails pages newest first. Q is intentionally simple search over
// sender, subject, recipient, tag values, herald id and provider message id;
// it is not a search engine.
func (s *Store) ListEmails(ctx context.Context, projectID string, filter EmailFilter) ([]Email, string, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	plan := emailQPlan{}
	if filter.Q != "" {
		plan = s.emailQPlan(ctx, projectID, emailMode(filter.Mode), filter.Q)
	}
	where, args := emailListWhere(projectID, filter, true, plan)
	if filter.Cursor != "" {
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM emails WHERE project_id = $1 AND id = $2)`, projectID, filter.Cursor).Scan(&exists); err != nil {
			return nil, "", err
		}
		if !exists {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, filter.Cursor)
		where += fmt.Sprintf(" AND id < $%d", len(args))
	}
	beforeCursor := filter.BeforeCursor
	order := "id DESC"
	if beforeCursor != "" {
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM emails WHERE project_id = $1 AND id = $2)`, projectID, beforeCursor).Scan(&exists); err != nil {
			return nil, "", err
		}
		if !exists {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, beforeCursor)
		where += fmt.Sprintf(" AND id > $%d", len(args))
		order = "id ASC"
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(ctx, `SELECT `+emailListColumns+` FROM emails WHERE `+where+`
		ORDER BY `+order+` LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, "", fmt.Errorf("list emails: %w", err)
	}
	defer rows.Close()
	var out []Email
	for rows.Next() {
		e, err := s.scanEmail(rows)
		if err != nil {
			return nil, "", fmt.Errorf("scan email: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if beforeCursor != "" {
		// ASC fetch: a (limit+1)th row means the page before this one
		// exists; drop the farthest row, then present newest first.
		if len(out) > limit {
			next = out[limit].ID
			out = out[:limit]
		}
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
	} else if len(out) > limit {
		next = out[limit-1].ID
		out = out[:limit]
	}
	if len(out) > 0 {
		if err := s.attachRecipientsBulk(ctx, out); err != nil {
			return nil, "", err
		}
	}
	return out, next, nil
}

// attachRecipientsBulk fills every row's Recipients with one query instead
// of one per email on the page. Ordering matches emailRecipients exactly
// (kind to/cc/bcc, then address); email_recipients has no id column, so
// the per-email order is reproduced by the same CASE.
func (s *Store) attachRecipientsBulk(ctx context.Context, out []Email) error {
	ids := make([]string, len(out))
	index := make(map[string]int, len(out))
	for i := range out {
		ids[i] = out[i].ID
		index[out[i].ID] = i
	}
	rows, err := s.db.Query(ctx, `
		SELECT email_id, kind, address, status FROM email_recipients
		WHERE email_id = ANY($1)
		ORDER BY email_id, CASE kind WHEN 'to' THEN 0 WHEN 'cc' THEN 1 ELSE 2 END, address`, ids)
	if err != nil {
		return fmt.Errorf("email recipients: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var emailID string
		var r Recipient
		if err := rows.Scan(&emailID, &r.Kind, &r.Address, &r.Status); err != nil {
			return fmt.Errorf("scan recipient: %w", err)
		}
		i, ok := index[emailID]
		if !ok {
			continue
		}
		out[i].Recipients = append(out[i].Recipients, r)
	}
	return rows.Err()
}

// DirectPerDestinationConcurrency caps how many direct-delivery emails may
// be in flight (status 'sending', not yet stale) to the same destination
// domain at once, across every worker claiming from this outbox. Three is
// deliberately conservative for port-25 delivery to a recipient's MX: many
// receiving MTAs throttle or defer senders that open many parallel sessions
// to one domain, and a single herald worker hands off one email at a time,
// so the cap only binds when several workers (or processes) claim at once.
// It is a named constant like the other store caps (MaxProviderChainLength);
// there is no env or API override yet.
const DirectPerDestinationConcurrency = 3

// ClaimEmail atomically moves one due outbound row to sending. It is
// ClaimEmails with limit 1. A crashed sending row becomes claimable
// again after two minutes; the provider handoff is idempotent because
// SMTP either accepts the message or the retry is a new attempt the
// operator can inspect. providerName is the instance provider's name,
// used in the attempted event unless the sending domain selects a
// provider row, whose type and id are recorded instead.
//
// Ordering: rows without the fan-out "broadcast" tag claim before
// broadcast-tagged rows (FIFO within each class), matching the
// emails_outbox_priority index. Only the fan-out path sets that tag, so
// transactional mail inserted behind a draining broadcast is claimed
// next instead of queueing behind the whole campaign; broadcast rows
// still drain in order whenever no transactional work is due.
//
// Direct rows (the sending domain's selected provider row, its failover
// chain's first entry, the project's default row, or the instance provider
// is 'direct') get two extra rules, evaluated against the destination
// domains of the email's recipients:
//
//   - Cap: a direct candidate is skipped while DirectPerDestinationConcurrency
//     or more direct emails to any of its destination domains are already
//     sending (fresh rows only; a stale 'sending' row past the two-minute
//     reclaim window no longer counts). Other destination domains and other
//     providers are never blocked by a capped domain — the claim moves on
//     to the next due row, so one busy destination cannot starve the rest.
//     The count is taken at selection time, so workers claiming in the
//     same instant can overshoot briefly; the next claim sees the cap.
//   - Fairness: direct candidates order by that same in-flight count
//     before FIFO, so a destination with nothing in flight is claimed
//     ahead of one already sending (round-robin-ish across domains).
//     Non-direct rows count as zero and keep their relative FIFO order.
//
// The retry schedule is untouched: a capped row simply stays queued and is
// reconsidered on the next claim, like any not-yet-due row.
