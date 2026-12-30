package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// DomainTrackingValues are the per-domain overrides written by the tracking
// API. Nil means inherit the project setting.
type DomainTrackingValues struct {
	Open           *bool
	Click          *bool
	Plaintext      *bool
	Metadata       *bool
	RequireConsent *bool
	Domain         *string
}

// SetDomainTracking stores a domain's tracking overrides. A new custom
// tracking domain starts pending with no check time; re-saving the same one
// keeps its verification; nil clears it (status unset).
func (s *Store) SetDomainTracking(ctx context.Context, projectID, domainID string, v DomainTrackingValues, actor EventActor) (Domain, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Domain{}, fmt.Errorf("begin set domain tracking: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var curDomain *string
	var curStatus string
	var curChecked *time.Time
	err = tx.QueryRow(ctx, `SELECT tracking_domain, tracking_domain_status, tracking_domain_checked_at FROM domains WHERE project_id = $1 AND id = $2 FOR UPDATE`, projectID, domainID).
		Scan(&curDomain, &curStatus, &curChecked)
	if errors.Is(err, pgx.ErrNoRows) {
		return Domain{}, ErrNotFound
	}
	if err != nil {
		return Domain{}, fmt.Errorf("read domain tracking state: %w", err)
	}
	status, checked := curStatus, curChecked
	if status == "" {
		status = "unset"
	}
	if v.Domain == nil {
		status, checked = "unset", nil
	} else if curDomain == nil || *curDomain != *v.Domain {
		status, checked = "pending", nil
	}
	d, err := scanDomain(tx.QueryRow(ctx, `
		UPDATE domains SET tracking_open = $3, tracking_click = $4, tracking_plaintext = $5,
			tracking_metadata = $6, tracking_require_consent = $7, tracking_domain = $8,
			tracking_domain_status = $9, tracking_domain_checked_at = $10
		WHERE project_id = $1 AND id = $2
		RETURNING `+domainColumns, projectID, domainID, v.Open, v.Click, v.Plaintext, v.Metadata, v.RequireConsent, v.Domain, status, checked))
	if err != nil {
		return Domain{}, fmt.Errorf("set domain tracking: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "domain.updated", "domain", d.ID, map[string]any{
		"name": d.Name, "tracking": true,
	}, actor); err != nil {
		return Domain{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Domain{}, fmt.Errorf("commit set domain tracking: %w", err)
	}
	return d, nil
}

// MarkDomainTrackingChecked persists the CNAME check outcome for a domain's
// optional custom tracking host.
func (s *Store) MarkDomainTrackingChecked(ctx context.Context, projectID, domainID, status string) (Domain, error) {
	d, err := scanDomain(s.db.QueryRow(ctx, `
		UPDATE domains SET tracking_domain_status = $3, tracking_domain_checked_at = now()
		WHERE project_id = $1 AND id = $2
		RETURNING `+domainColumns, projectID, domainID, status))
	if errors.Is(err, pgx.ErrNoRows) {
		return Domain{}, ErrNotFound
	}
	if err != nil {
		return Domain{}, fmt.Errorf("mark domain tracking checked: %w", err)
	}
	return d, nil
}

// ResolveTrackingSettings returns the project's tracking settings with the
// sending domain's non-null overrides applied, including a verified
// per-domain tracking host. This is the resolver the outbox uses on the send
// path: most specific non-null value wins, project remains the fallback.
func (s *Store) ResolveTrackingSettings(ctx context.Context, projectID, senderDomain string) (TrackingSettings, error) {
	ts, err := s.TrackingSettings(ctx, projectID)
	if err != nil || senderDomain == "" {
		return ts, err
	}
	var open, click, plaintext, metadata, requireConsent *bool
	var domain *string
	var status string
	var checked *time.Time
	err = s.db.QueryRow(ctx, `
		SELECT tracking_open, tracking_click, tracking_plaintext, tracking_metadata,
			tracking_require_consent, tracking_domain, tracking_domain_status, tracking_domain_checked_at
		FROM domains WHERE project_id = $1 AND lower(name) = lower($2)`, projectID, senderDomain).
		Scan(&open, &click, &plaintext, &metadata, &requireConsent, &domain, &status, &checked)
	if errors.Is(err, pgx.ErrNoRows) {
		return ts, nil
	}
	if err != nil {
		return TrackingSettings{}, fmt.Errorf("read domain tracking settings: %w", err)
	}
	if open != nil {
		ts.Open = *open
	}
	if click != nil {
		ts.Click = *click
	}
	if plaintext != nil {
		ts.Plaintext = *plaintext
	}
	if metadata != nil {
		ts.Metadata = *metadata
	}
	if requireConsent != nil {
		ts.RequireConsent = *requireConsent
	}
	// A domain-level tracking host replaces the project host when set;
	// like the project host, an unverified one falls back to the instance
	// public URL in tracking.Base rather than silently using the project's.
	if domain != nil && *domain != "" {
		ts.Domain = domain
		ts.Status = status
		ts.CheckedAt = checked
	}
	ts.Enabled = ts.Open || ts.Click
	return ts, nil
}
