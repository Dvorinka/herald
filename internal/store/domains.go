package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/domainname"
	"github.com/Dvorinka/herald/internal/id"
)

// MaxProviderChainLength caps a domain's failover chain (§4.3): one outbox
// claim tries each entry at most once, so the cap also bounds handoffs per
// claim. The migration CHECK enforces the same bound.
const MaxProviderChainLength = 5

type Domain struct {
	ID         string
	ProjectID  string
	Name       string
	Status     string
	Sending    bool
	Receiving  bool
	Provider   *string
	ProviderID *string
	// ProviderChain is the ordered failover chain (first is primary);
	// empty keeps the legacy provider_id selection. The API mirrors a
	// non-empty chain's first entry into ProviderID.
	ProviderChain        []string
	Region               *string
	DKIMSelector         string
	DKIMPrivateEncrypted []byte
	DKIMPublicKey        *string
	CheckedAt            *time.Time
	// DNSDrift and DNSCheckedAt are written only by the daily domain
	// health checker: drift means a verified domain's required records
	// no longer resolve to their expected values.
	DNSDrift     bool
	DNSCheckedAt *time.Time
	// Blocklisted and BlocklistCheckedAt are written only by the daily
	// blocklist check: the zones the sending domain (or an IP it resolves
	// to) is listed on at its last pass; empty means clean.
	Blocklisted        []string
	BlocklistCheckedAt *time.Time
	// MtaStsMode is the MTA-STS hosting switch for a receiving domain:
	// off, testing or enforce (see GET /v1/domains/{id}/mta-sts.txt).
	MtaStsMode string
	// Per-domain tracking overrides: nil inherits the project setting.
	TrackingOpen           *bool
	TrackingClick          *bool
	TrackingPlaintext      *bool
	TrackingMetadata       *bool
	TrackingRequireConsent *bool
	TrackingDomain         *string
	TrackingDomainStatus   string
	TrackingDomainChecked  *time.Time
	CreatedAt              time.Time
}

func scanDomain(row pgx.Row) (Domain, error) {
	var d Domain
	err := row.Scan(&d.ID, &d.ProjectID, &d.Name, &d.Status, &d.Sending, &d.Receiving, &d.Provider, &d.ProviderID, &d.Region,
		&d.DKIMSelector, &d.DKIMPrivateEncrypted, &d.DKIMPublicKey, &d.CheckedAt, &d.DNSDrift, &d.DNSCheckedAt, &d.MtaStsMode, &d.CreatedAt, &d.ProviderChain, &d.Blocklisted, &d.BlocklistCheckedAt,
		&d.TrackingOpen, &d.TrackingClick, &d.TrackingPlaintext, &d.TrackingMetadata, &d.TrackingRequireConsent, &d.TrackingDomain, &d.TrackingDomainStatus, &d.TrackingDomainChecked)
	if err == nil && d.ProviderChain == nil {
		d.ProviderChain = []string{}
	}
	if err == nil && d.Blocklisted == nil {
		d.Blocklisted = []string{}
	}
	return d, err
}

const domainColumns = `id, project_id, name, status, sending, receiving, provider, provider_id, region, dkim_selector,
	dkim_private_encrypted, dkim_public_key, checked_at, dns_drift, dns_checked_at, mta_sts_mode, created_at, provider_chain, blocklisted, blocklist_checked_at,
	tracking_open, tracking_click, tracking_plaintext, tracking_metadata, tracking_require_consent, tracking_domain, tracking_domain_status, tracking_domain_checked_at`

func (s *Store) CreateDomain(ctx context.Context, projectID, name string, provider, providerID, region *string, privateEncrypted []byte, publicKey *string, actors ...EventActor) (Domain, error) {
	normalized, ok := domainname.Normalize(name)
	if !ok {
		return Domain{}, fmt.Errorf("create domain: invalid domain name %q", name)
	}
	return s.CreateDomainWithFlags(ctx, projectID, normalized, true, true, provider, providerID, region, privateEncrypted, publicKey, actors...)
}

func (s *Store) CreateDomainWithFlags(ctx context.Context, projectID, name string, sending, receiving bool, provider, providerID, region *string, privateEncrypted []byte, publicKey *string, actors ...EventActor) (Domain, error) {
	normalized, ok := domainname.Normalize(name)
	if !ok {
		return Domain{}, fmt.Errorf("create domain: invalid domain name %q", name)
	}
	name = normalized
	d := Domain{ID: id.New("dom"), ProjectID: projectID, Name: name, Status: "pending", Sending: sending, Receiving: receiving,
		Provider: provider, ProviderID: providerID, ProviderChain: []string{}, Region: region, DKIMSelector: "herald", DKIMPrivateEncrypted: privateEncrypted, DKIMPublicKey: publicKey, MtaStsMode: "off", Blocklisted: []string{}}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Domain{}, fmt.Errorf("begin create domain: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	err = tx.QueryRow(ctx, `
		INSERT INTO domains (id, project_id, name, sending, receiving, provider, provider_id, region, dkim_private_encrypted, dkim_public_key)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING created_at`, d.ID, projectID, name, sending, receiving, provider, providerID, region, privateEncrypted, publicKey,
	).Scan(&d.CreatedAt)
	if isUniqueViolation(err) {
		return Domain{}, ErrExists
	}
	if err != nil {
		return Domain{}, fmt.Errorf("create domain: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "domain.created", "domain", d.ID, map[string]any{
		"name": d.Name, "sending": sending, "receiving": receiving, "provider": provider, "provider_id": providerID,
	}, firstActor(actors)); err != nil {
		return Domain{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Domain{}, fmt.Errorf("commit create domain: %w", err)
	}
	return d, nil
}

func (s *Store) ListDomains(ctx context.Context, projectID string) ([]Domain, error) {
	rows, err := s.db.Query(ctx, `SELECT `+domainColumns+` FROM domains WHERE project_id = $1 ORDER BY name`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list domains: %w", err)
	}
	defer rows.Close()
	var out []Domain
	for rows.Next() {
		d, err := scanDomain(rows)
		if err != nil {
			return nil, fmt.Errorf("scan domain: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) GetDomain(ctx context.Context, projectID, domainID string) (Domain, error) {
	d, err := scanDomain(s.db.QueryRow(ctx, `SELECT `+domainColumns+` FROM domains WHERE project_id = $1 AND id = $2`, projectID, domainID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Domain{}, ErrNotFound
	}
	if err != nil {
		return Domain{}, fmt.Errorf("read domain: %w", err)
	}
	return d, nil
}

func (s *Store) DomainByName(ctx context.Context, projectID, name string) (Domain, error) {
	d, err := scanDomain(s.db.QueryRow(ctx, `SELECT `+domainColumns+` FROM domains WHERE project_id = $1 AND lower(name) = lower($2)`, projectID, name))
	if errors.Is(err, pgx.ErrNoRows) {
		return Domain{}, ErrNotFound
	}
	if err != nil {
		return Domain{}, fmt.Errorf("read domain by name: %w", err)
	}
	return d, nil
}

// DeleteDomain removes a domain and its key material. Nothing references
// domains by FK — emails carry the sender address and events keep the id as
// history — so the only in-use guard is in-flight mail: deleting under a
// queued, scheduled or sending message would silently drop its DKIM
// signature (the worker signs by domain lookup at handoff).
func (s *Store) DeleteDomain(ctx context.Context, projectID, domainID string, actor EventActor) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var name string
	err = tx.QueryRow(ctx, `SELECT name FROM domains WHERE project_id = $1 AND id = $2 FOR UPDATE`, projectID, domainID).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lock domain: %w", err)
	}
	var inFlight int
	err = tx.QueryRow(ctx, `
		SELECT count(*) FROM emails
		WHERE project_id = $1 AND status IN ('scheduled', 'queued', 'sending')
		  AND lower(regexp_replace(sender, '^.*@([^>@\s]+)>?\s*$', '\1')) = lower($2)`, projectID, name,
	).Scan(&inFlight)
	if err != nil {
		return fmt.Errorf("count in-flight mail: %w", err)
	}
	if inFlight > 0 {
		return ErrInUse
	}
	if _, err := tx.Exec(ctx, `DELETE FROM domains WHERE id = $1`, domainID); err != nil {
		return fmt.Errorf("delete domain: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "domain.deleted", "domain", domainID, map[string]any{
		"name": name,
	}, actor); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit domain delete: %w", err)
	}
	return nil
}

// ReceivingDomainByName resolves the project that owns inbound mail for an
// MX recipient domain. If duplicate project rows name the same domain, the
// oldest row wins deterministically; a later duplicate cannot redirect mail.
func (s *Store) ReceivingDomainByName(ctx context.Context, name string) (Domain, error) {
	d, err := scanDomain(s.db.QueryRow(ctx, `
		SELECT `+domainColumns+` FROM domains
		WHERE lower(name) = lower($1) AND receiving
		ORDER BY created_at ASC, id ASC LIMIT 1`, name))
	if errors.Is(err, pgx.ErrNoRows) {
		return Domain{}, ErrNotFound
	}
	if err != nil {
		return Domain{}, fmt.Errorf("read receiving domain by name: %w", err)
	}
	return d, nil
}

func (s *Store) MarkDomainChecked(ctx context.Context, domainID, status string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var projectID, previous string
	err = tx.QueryRow(ctx, `SELECT project_id, status FROM domains WHERE id = $1 FOR UPDATE`, domainID).Scan(&projectID, &previous)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lock domain: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE domains SET status = $2, checked_at = now() WHERE id = $1`, domainID, status); err != nil {
		return fmt.Errorf("mark domain checked: %w", err)
	}
	if previous != status {
		typ, detail := "domain.failed", "The required DNS records were not all found"
		if status == "verified" {
			typ, detail = "domain.verified", "The required DNS records were found"
		}
		if _, err := insertEventTx(ctx, tx, projectID, typ, "domain", domainID, map[string]any{"detail": detail}); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit domain check: %w", err)
	}
	return nil
}

// UpdateDomainFlags sets a domain's sending/receiving switches. Status and
// provider selection are untouched: turning a domain back on does not
// re-verify DNS, and turning it off does not unverify it.
func (s *Store) UpdateDomainFlags(ctx context.Context, projectID, domainID string, sending, receiving bool, actor EventActor) (Domain, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Domain{}, fmt.Errorf("begin update domain flags: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	d, err := scanDomain(tx.QueryRow(ctx, `
		UPDATE domains SET sending = $3, receiving = $4
		WHERE project_id = $1 AND id = $2 RETURNING `+domainColumns, projectID, domainID, sending, receiving))
	if errors.Is(err, pgx.ErrNoRows) {
		return Domain{}, ErrNotFound
	}
	if err != nil {
		return Domain{}, fmt.Errorf("update domain flags: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "domain.updated", "domain", d.ID, map[string]any{
		"name": d.Name, "sending": sending, "receiving": receiving,
	}, actor); err != nil {
		return Domain{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Domain{}, fmt.Errorf("commit update domain flags: %w", err)
	}
	return d, nil
}

// SetDomainProvider changes a domain's provider selection. provider is the
// effective provider type after the change (the selected provider's type,
// or the instance provider when clearing), kept in sync with provider_id
// so record checks need no join. chain replaces the failover chain
// wholesale (nil/empty clears it): a lone provider_id change passes an
// empty chain, a chain whose primary differs passes the new chain with
// its first entry as providerID. When privateEncrypted is non-nil the
// domain gains that DKIM key (switching to an smtp provider); otherwise
// stored key material is untouched. The domain returns to pending until
// DNS is re-checked.
func (s *Store) SetDomainProvider(ctx context.Context, projectID, domainID string, providerID, provider, region *string, privateEncrypted []byte, publicKey *string, chain []string, actor EventActor) (Domain, error) {
	if chain == nil {
		chain = []string{}
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Domain{}, fmt.Errorf("begin set domain provider: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	query := `
		UPDATE domains SET provider_id = $3, provider = $4, region = $5, status = 'pending', checked_at = NULL, provider_chain = $6`
	args := []any{projectID, domainID, providerID, provider, region, chain}
	if privateEncrypted != nil {
		query += `, dkim_private_encrypted = $7, dkim_public_key = $8`
		args = append(args, privateEncrypted, publicKey)
	}
	query += ` WHERE project_id = $1 AND id = $2 RETURNING ` + domainColumns
	d, err := scanDomain(tx.QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return Domain{}, ErrNotFound
	}
	if err != nil {
		return Domain{}, fmt.Errorf("set domain provider: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "domain.provider_changed", "domain", d.ID, map[string]any{
		"name": d.Name, "provider": provider, "provider_id": providerID, "region": region, "provider_chain": chain,
	}, actor); err != nil {
		return Domain{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Domain{}, fmt.Errorf("commit set domain provider: %w", err)
	}
	return d, nil
}

// SetDomainProviderChain replaces only the failover chain. It is the path
// for a chain edit that keeps the current primary (chain[0] is the selected
// provider, or the chain is empty): DNS depends on the primary, so the
// verified status stands. Callers must already have validated that every
// id names a provider in the project and deduplicated the list.
func (s *Store) SetDomainProviderChain(ctx context.Context, projectID, domainID string, chain []string, actor EventActor) (Domain, error) {
	if chain == nil {
		chain = []string{}
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Domain{}, fmt.Errorf("begin set domain provider chain: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	d, err := scanDomain(tx.QueryRow(ctx, `
		UPDATE domains SET provider_chain = $3
		WHERE project_id = $1 AND id = $2 RETURNING `+domainColumns, projectID, domainID, chain))
	if errors.Is(err, pgx.ErrNoRows) {
		return Domain{}, ErrNotFound
	}
	if err != nil {
		return Domain{}, fmt.Errorf("set domain provider chain: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "domain.provider_changed", "domain", d.ID, map[string]any{
		"name": d.Name, "provider_chain": chain,
	}, actor); err != nil {
		return Domain{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Domain{}, fmt.Errorf("commit set domain provider chain: %w", err)
	}
	return d, nil
}

// ListVerifiedDomains returns every domain whose required records were
// found at verification — the population the daily health checker
// re-resolves. Pending and failing domains never established that their
// records resolved, so missing records there are not drift.
func (s *Store) ListVerifiedDomains(ctx context.Context) ([]Domain, error) {
	rows, err := s.db.Query(ctx, `SELECT `+domainColumns+` FROM domains WHERE status = 'verified' ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("list verified domains: %w", err)
	}
	defer rows.Close()
	var out []Domain
	for rows.Next() {
		d, err := scanDomain(rows)
		if err != nil {
			return nil, fmt.Errorf("scan domain: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SetDomainHealth records one health-check pass for a domain: whether its
// required records still resolve to the expected values, and when the
// check ran.
func (s *Store) SetDomainHealth(ctx context.Context, domainID string, drift bool, checkedAt time.Time) error {
	if _, err := s.db.Exec(ctx, `UPDATE domains SET dns_drift = $2, dns_checked_at = $3 WHERE id = $1`, domainID, drift, checkedAt); err != nil {
		return fmt.Errorf("set domain health: %w", err)
	}
	return nil
}

// DriftingDomainNames returns the names of a project's domains currently
// flagged with DNS drift, name-ordered for stable alert text.
func (s *Store) DriftingDomainNames(ctx context.Context, projectID string) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT name FROM domains WHERE project_id = $1 AND dns_drift ORDER BY name`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list drifting domains: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan drifting domain: %w", err)
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// SetDomainBlocklist records one blocklist-check pass for a domain: the
// zones it is listed on (empty when clean) and when the check ran.
func (s *Store) SetDomainBlocklist(ctx context.Context, domainID string, zones []string, checkedAt time.Time) error {
	if zones == nil {
		zones = []string{}
	}
	if _, err := s.db.Exec(ctx, `UPDATE domains SET blocklisted = $2, blocklist_checked_at = $3 WHERE id = $1`, domainID, zones, checkedAt); err != nil {
		return fmt.Errorf("set domain blocklist: %w", err)
	}
	return nil
}

// BlocklistedDomainNames returns the names of a project's domains currently
// listed on at least one blocklist, name-ordered for stable alert text.
func (s *Store) BlocklistedDomainNames(ctx context.Context, projectID string) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT name FROM domains WHERE project_id = $1 AND cardinality(blocklisted) > 0 ORDER BY name`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list blocklisted domains: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan blocklisted domain: %w", err)
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// SetDomainMtaStsMode sets a domain's MTA-STS hosting switch (off, testing
// or enforce). mode must already be validated by the caller.
func (s *Store) SetDomainMtaStsMode(ctx context.Context, projectID, domainID, mode string, actor EventActor) (Domain, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Domain{}, fmt.Errorf("begin update domain mta-sts mode: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	d, err := scanDomain(tx.QueryRow(ctx, `
		UPDATE domains SET mta_sts_mode = $3
		WHERE project_id = $1 AND id = $2
		RETURNING `+domainColumns, projectID, domainID, mode))
	if errors.Is(err, pgx.ErrNoRows) {
		return Domain{}, ErrNotFound
	}
	if err != nil {
		return Domain{}, fmt.Errorf("update domain mta-sts mode: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "domain.updated", "domain", d.ID, map[string]any{
		"name": d.Name, "mta_sts_mode": mode,
	}, actor); err != nil {
		return Domain{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Domain{}, fmt.Errorf("commit update domain mta-sts mode: %w", err)
	}
	return d, nil
}

func (s *Store) UpdateDomainSwitches(ctx context.Context, projectID, domainID string, sending, receiving bool, actor EventActor) (Domain, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Domain{}, fmt.Errorf("begin update domain switches: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	d, err := scanDomain(tx.QueryRow(ctx, `
		UPDATE domains SET sending = $3, receiving = $4
		WHERE project_id = $1 AND id = $2
		RETURNING `+domainColumns, projectID, domainID, sending, receiving))
	if errors.Is(err, pgx.ErrNoRows) {
		return Domain{}, ErrNotFound
	}
	if err != nil {
		return Domain{}, fmt.Errorf("update domain switches: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "domain.updated", "domain", d.ID, map[string]any{
		"name": d.Name, "sending": sending, "receiving": receiving,
	}, actor); err != nil {
		return Domain{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Domain{}, fmt.Errorf("commit update domain switches: %w", err)
	}
	return d, nil
}
