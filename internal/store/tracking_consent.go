package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
)

// Consent purposes and statuses accepted by the ledger. Tracking purposes
// gate the corresponding collection point when a project turns on
// tracking_require_consent; marketing purposes are available for external
// consent platforms to write through the same ledger.
var consentPurposes = map[string]bool{
	"tracking.open": true, "tracking.click": true, "tracking.profile": true,
	"marketing.email": true, "marketing.sms": true,
}

var consentStatuses = map[string]bool{"granted": true, "refused": true, "withdrawn": true}

func ValidConsentPurpose(p string) bool { return consentPurposes[p] }
func ValidConsentStatus(s string) bool  { return consentStatuses[s] }

// ContactConsent is one append-only consent ledger entry.
type ContactConsent struct {
	ID         string
	ProjectID  string
	ContactID  string
	Purpose    string
	Status     string
	Source     string
	Evidence   json.RawMessage
	RecordedAt time.Time
}

// RecordContactConsent appends one consent decision and its audit event in
// one transaction. The latest row per (contact, purpose) wins.
func (s *Store) RecordContactConsent(ctx context.Context, projectID, contactID, purpose, status, source string, evidence json.RawMessage, actor EventActor) (ContactConsent, error) {
	if !ValidConsentPurpose(purpose) {
		return ContactConsent{}, fmt.Errorf("invalid consent purpose %q", purpose)
	}
	if !ValidConsentStatus(status) {
		return ContactConsent{}, fmt.Errorf("invalid consent status %q", status)
	}
	if len(evidence) == 0 {
		evidence = json.RawMessage("{}")
	}
	if _, err := s.GetContact(ctx, projectID, contactID); err != nil {
		return ContactConsent{}, err
	}
	c := ContactConsent{ID: id.New("cc"), ProjectID: projectID, ContactID: contactID, Purpose: purpose, Status: status, Source: source, Evidence: evidence}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return ContactConsent{}, fmt.Errorf("begin record consent: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := tx.QueryRow(ctx, `
		INSERT INTO contact_consents (id, project_id, contact_id, purpose, status, source, evidence)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING recorded_at`,
		c.ID, projectID, contactID, purpose, status, source, evidence).Scan(&c.RecordedAt); err != nil {
		return ContactConsent{}, fmt.Errorf("insert consent: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "contact.consent_recorded", "contact", contactID, map[string]any{
		"purpose": purpose, "status": status, "source": source,
	}, actor); err != nil {
		return ContactConsent{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ContactConsent{}, fmt.Errorf("commit consent: %w", err)
	}
	return c, nil
}

// ListContactConsents returns the latest decision per purpose for a contact,
// sorted by purpose.
func (s *Store) ListContactConsents(ctx context.Context, projectID, contactID string) ([]ContactConsent, error) {
	if _, err := s.GetContact(ctx, projectID, contactID); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `
		SELECT DISTINCT ON (purpose) id, project_id, contact_id, purpose, status, source, evidence, recorded_at
		FROM contact_consents
		WHERE project_id = $1 AND contact_id = $2
		ORDER BY purpose, recorded_at DESC, id DESC`, projectID, contactID)
	if err != nil {
		return nil, fmt.Errorf("list consents: %w", err)
	}
	defer rows.Close()
	var out []ContactConsent
	for rows.Next() {
		var c ContactConsent
		if err := rows.Scan(&c.ID, &c.ProjectID, &c.ContactID, &c.Purpose, &c.Status, &c.Source, &c.Evidence, &c.RecordedAt); err != nil {
			return nil, err
		}
		if len(c.Evidence) == 0 {
			c.Evidence = json.RawMessage("{}")
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ContactConsentGranted reports whether the contact's latest decision for
// purpose is granted. A missing contact or row is not granted.
func (s *Store) ContactConsentGranted(ctx context.Context, projectID, contactID, purpose string) (bool, error) {
	var status string
	err := s.db.QueryRow(ctx, `
		SELECT status FROM contact_consents
		WHERE project_id = $1 AND contact_id = $2 AND purpose = $3
		ORDER BY recorded_at DESC, id DESC LIMIT 1`, projectID, contactID, purpose).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read consent: %w", err)
	}
	return status == "granted", nil
}

// RecipientsConsent reports whether every recipient address maps to a
// contact whose latest consent for purpose is granted, and returns the
// single contact id when there is exactly one recipient (used to stamp
// withdrawable tokens).
func (s *Store) RecipientsConsent(ctx context.Context, projectID string, emails []string, purpose string) (bool, string, error) {
	if len(emails) == 0 {
		return false, "", nil
	}
	single := ""
	all := true
	for _, email := range emails {
		c, err := s.GetContactByEmail(ctx, projectID, email)
		if errors.Is(err, ErrNotFound) {
			all = false
			continue
		}
		if err != nil {
			return false, "", err
		}
		if len(emails) == 1 {
			single = c.ID
		}
		ok, err := s.ContactConsentGranted(ctx, projectID, c.ID, purpose)
		if err != nil {
			return false, "", err
		}
		if !ok {
			all = false
		}
	}
	return all, single, nil
}

// TrackingLink is one server-side target URL for a tracked recipient link.
// The signed token carries the link id, so the redirect never trusts a URL
// from the query string and link stats work without scanning mail bodies.
type TrackingLink struct {
	ID            string
	ProjectID     string
	SubjectType   string
	SubjectID     string
	Channel       string
	TargetURL     string
	TargetURLHash string
	Label         string
	CreatedAt     time.Time
}

// EnsureTrackingLink inserts or reuses the link row for one subject URL.
func (s *Store) EnsureTrackingLink(ctx context.Context, projectID, subjectType, subjectID, channel, targetURL, label string) (TrackingLink, error) {
	sum := sha256.Sum256([]byte(targetURL))
	l := TrackingLink{
		ID: id.New("tlk"), ProjectID: projectID, SubjectType: subjectType, SubjectID: subjectID,
		Channel: channel, TargetURL: targetURL, TargetURLHash: hex.EncodeToString(sum[:]), Label: label,
	}
	err := s.db.QueryRow(ctx, `
		INSERT INTO tracking_links (id, project_id, subject_type, subject_id, channel, target_url, target_url_hash, label)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (project_id, subject_type, subject_id, target_url_hash, label)
		DO UPDATE SET target_url = EXCLUDED.target_url
		RETURNING id, created_at`,
		l.ID, projectID, subjectType, subjectID, channel, targetURL, l.TargetURLHash, label).Scan(&l.ID, &l.CreatedAt)
	if err != nil {
		return TrackingLink{}, fmt.Errorf("ensure tracking link: %w", err)
	}
	return l, nil
}

func scanTrackingLink(row pgx.Row) (TrackingLink, error) {
	var l TrackingLink
	err := row.Scan(&l.ID, &l.ProjectID, &l.SubjectType, &l.SubjectID, &l.Channel, &l.TargetURL, &l.TargetURLHash, &l.Label, &l.CreatedAt)
	return l, err
}

func (s *Store) GetTrackingLink(ctx context.Context, projectID, linkID string) (TrackingLink, error) {
	l, err := scanTrackingLink(s.db.QueryRow(ctx, `
		SELECT id, project_id, subject_type, subject_id, channel, target_url, target_url_hash, label, created_at
		FROM tracking_links WHERE project_id = $1 AND id = $2`, projectID, linkID))
	if errors.Is(err, pgx.ErrNoRows) {
		return TrackingLink{}, ErrNotFound
	}
	if err != nil {
		return TrackingLink{}, fmt.Errorf("read tracking link: %w", err)
	}
	return l, nil
}

// TrackingLinkStat is per-link click aggregation for one or more subjects.
type TrackingLinkStat struct {
	ID             string
	TargetURL      string
	Label          string
	Channel        string
	SubjectType    string
	SubjectID      string
	Clicks         int
	HumanClicks    int
	UniqueClicks   int
	FirstClickedAt *time.Time
	LastClickedAt  *time.Time
	CreatedAt      time.Time
}

// TrackingLinkStats aggregates click events for links, optionally filtered
// by subject id and channel. Old click events without a link_id still match
// by subject + target URL.
func (s *Store) TrackingLinkStats(ctx context.Context, projectID, subjectID, channel string) ([]TrackingLinkStat, error) {
	rows, err := s.db.Query(ctx, `
		SELECT l.id, l.target_url, l.label, l.channel, l.subject_type, l.subject_id, l.created_at,
		       count(ev.id)::int,
		       count(ev.id) FILTER (WHERE coalesce(ev.data->>'bot', 'false') <> 'true')::int,
		       count(DISTINCT ev.subject_id) FILTER (WHERE coalesce(ev.data->>'bot', 'false') <> 'true')::int,
		       min(ev.created_at), max(ev.created_at)
		FROM tracking_links l
		LEFT JOIN events ev ON ev.project_id = l.project_id
		  AND ev.type IN ('email.clicked', 'sms.clicked', 'push.clicked')
		  AND (ev.data->>'link_id' = l.id
		       OR (coalesce(ev.data->>'link_id', '') = '' AND ev.data->>'url' = l.target_url AND ev.subject_id = l.subject_id))
		WHERE l.project_id = $1
		  AND ($2 = '' OR l.subject_id = $2)
		  AND ($3 = '' OR l.channel = $3)
		GROUP BY l.id, l.target_url, l.label, l.channel, l.subject_type, l.subject_id, l.created_at
		ORDER BY count(ev.id) FILTER (WHERE coalesce(ev.data->>'bot', 'false') <> 'true') DESC, l.created_at DESC
		LIMIT 500`, projectID, subjectID, channel)
	if err != nil {
		return nil, fmt.Errorf("tracking link stats: %w", err)
	}
	defer rows.Close()
	var out []TrackingLinkStat
	for rows.Next() {
		var st TrackingLinkStat
		if err := rows.Scan(&st.ID, &st.TargetURL, &st.Label, &st.Channel, &st.SubjectType, &st.SubjectID, &st.CreatedAt,
			&st.Clicks, &st.HumanClicks, &st.UniqueClicks, &st.FirstClickedAt, &st.LastClickedAt); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// DeliverabilityReport is one imported aggregate report (Google Postmaster
// snapshot or seed-placement result). It is domain-level, never linked to a
// contact.
type DeliverabilityReport struct {
	ID          string
	ProjectID   string
	Domain      string
	Kind        string
	PeriodStart time.Time
	PeriodEnd   time.Time
	Source      string
	Summary     json.RawMessage
	Payload     json.RawMessage
	CreatedAt   time.Time
}

type DeliverabilityReportInput struct {
	Domain      string
	Kind        string
	PeriodStart time.Time
	PeriodEnd   time.Time
	Source      string
	Summary     json.RawMessage
	Payload     json.RawMessage
}

func (s *Store) CreateDeliverabilityReport(ctx context.Context, projectID string, in DeliverabilityReportInput) (DeliverabilityReport, error) {
	if in.Kind != "postmaster" && in.Kind != "seed" {
		return DeliverabilityReport{}, fmt.Errorf("invalid deliverability report kind %q", in.Kind)
	}
	if len(in.Summary) == 0 {
		in.Summary = json.RawMessage("{}")
	}
	if len(in.Payload) == 0 {
		in.Payload = json.RawMessage("{}")
	}
	r := DeliverabilityReport{
		ID: id.New("drp"), ProjectID: projectID, Domain: in.Domain, Kind: in.Kind,
		PeriodStart: in.PeriodStart, PeriodEnd: in.PeriodEnd, Source: in.Source,
		Summary: in.Summary, Payload: in.Payload,
	}
	if err := s.db.QueryRow(ctx, `
		INSERT INTO deliverability_reports (id, project_id, domain, kind, period_start, period_end, source, summary, payload)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING created_at`,
		r.ID, projectID, r.Domain, r.Kind, r.PeriodStart, r.PeriodEnd, r.Source, r.Summary, r.Payload).Scan(&r.CreatedAt); err != nil {
		return DeliverabilityReport{}, fmt.Errorf("create deliverability report: %w", err)
	}
	return r, nil
}

// CreatePostmasterReport inserts one daily Google Postmaster snapshot, or
// returns false when that day's snapshot already exists. The partial unique
// index added in 20261230160000 makes repeated polls idempotent.
func (s *Store) CreatePostmasterReport(ctx context.Context, projectID, domain string, day time.Time, summary, payload json.RawMessage) (bool, error) {
	if len(summary) == 0 {
		summary = json.RawMessage("{}")
	}
	if len(payload) == 0 {
		payload = json.RawMessage("{}")
	}
	start := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
	end := start.Add(24*time.Hour - time.Second)
	tag, err := s.db.Exec(ctx, `
		INSERT INTO deliverability_reports (id, project_id, domain, kind, period_start, period_end, source, summary, payload)
		VALUES ($1, $2, $3, 'postmaster', $4, $5, 'google_postmaster', $6, $7)
		ON CONFLICT (project_id, domain, kind, period_start, period_end, source)
		WHERE kind = 'postmaster' AND source = 'google_postmaster'
		DO NOTHING`,
		id.New("drp"), projectID, domain, start, end, summary, payload)
	if err != nil {
		return false, fmt.Errorf("create postmaster report: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

func (s *Store) ListDeliverabilityReports(ctx context.Context, projectID, domain, kind string, limit int) ([]DeliverabilityReport, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(ctx, `
		SELECT id, project_id, domain, kind, period_start, period_end, source, summary, payload, created_at
		FROM deliverability_reports
		WHERE project_id = $1 AND ($2 = '' OR domain = $2) AND ($3 = '' OR kind = $3)
		ORDER BY period_end DESC, created_at DESC LIMIT $4`, projectID, domain, kind, limit)
	if err != nil {
		return nil, fmt.Errorf("list deliverability reports: %w", err)
	}
	defer rows.Close()
	var out []DeliverabilityReport
	for rows.Next() {
		var r DeliverabilityReport
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.Domain, &r.Kind, &r.PeriodStart, &r.PeriodEnd, &r.Source, &r.Summary, &r.Payload, &r.CreatedAt); err != nil {
			return nil, err
		}
		if len(r.Summary) == 0 {
			r.Summary = json.RawMessage("{}")
		}
		if len(r.Payload) == 0 {
			r.Payload = json.RawMessage("{}")
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
