package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
)

type Suppression struct {
	ID        string
	ProjectID string
	Type      string
	Address   *string
	Domain    *string
	Reason    string
	Notes     *string
	CreatedAt time.Time
}

func (s *Store) CreateSuppression(ctx context.Context, projectID, typ string, address, domain *string, reason string, notes *string) (Suppression, error) {
	sup := Suppression{ID: id.New("sup"), ProjectID: projectID, Type: typ, Address: address, Domain: domain, Reason: reason, Notes: notes}
	err := s.db.QueryRow(ctx, `
		INSERT INTO suppressions (id, project_id, type, address, domain, reason, notes)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING created_at`, sup.ID, projectID, typ, address, domain, reason, notes,
	).Scan(&sup.CreatedAt)
	if isUniqueViolation(err) {
		return Suppression{}, ErrExists
	}
	if err != nil {
		return Suppression{}, fmt.Errorf("create suppression: %w", err)
	}
	return sup, nil
}

// ImportSuppressions inserts new entries in one transaction and skips ones
// that already exist for the project. Entries must be validated and
// normalized by the caller.
func (s *Store) ImportSuppressions(ctx context.Context, projectID string, entries []Suppression) (created, existing int, err error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("begin suppression import: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, sup := range entries {
		tag, err := tx.Exec(ctx, `
			INSERT INTO suppressions (id, project_id, type, address, domain, reason, notes)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT DO NOTHING`, id.New("sup"), projectID, sup.Type, sup.Address, sup.Domain, sup.Reason, sup.Notes)
		if err != nil {
			return 0, 0, fmt.Errorf("import suppression: %w", err)
		}
		if tag.RowsAffected() == 1 {
			created++
		} else {
			existing++
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, 0, fmt.Errorf("commit suppression import: %w", err)
	}
	return created, existing, nil
}

func (s *Store) ListSuppressions(ctx context.Context, projectID, typ, q, cursor string, limit int) ([]Suppression, string, error) {
	return s.listSuppressions(ctx, projectID, typ, q, cursor, limit, true)
}

// ListAllSuppressions returns every matching suppression for CSV export:
// same filters and order as ListSuppressions, but cursor/limit do not apply.
func (s *Store) ListAllSuppressions(ctx context.Context, projectID, typ, q string) ([]Suppression, error) {
	items, _, err := s.listSuppressions(ctx, projectID, typ, q, "", 0, false)
	return items, err
}

func (s *Store) listSuppressions(ctx context.Context, projectID, typ, q, cursor string, limit int, paginated bool) ([]Suppression, string, error) {
	if paginated && (limit <= 0 || limit > 200) {
		limit = 50
	}
	where := "project_id = $1"
	args := []any{projectID}
	if typ != "" {
		args = append(args, typ)
		where += fmt.Sprintf(" AND type = $%d", len(args))
	}
	if q != "" {
		args = append(args, likeContains(q))
		n := len(args)
		where += fmt.Sprintf(" AND (address ILIKE $%d OR domain ILIKE $%d OR reason ILIKE $%d)", n, n, n)
	}
	if paginated && cursor != "" {
		var cursorAt time.Time
		err := s.db.QueryRow(ctx, `SELECT created_at FROM suppressions WHERE project_id = $1 AND id = $2`, projectID, cursor).Scan(&cursorAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, "", ErrInvalidCursor
		}
		if err != nil {
			return nil, "", err
		}
		args = append(args, cursorAt, cursor)
		where += fmt.Sprintf(" AND (created_at, id) < ($%d, $%d)", len(args)-1, len(args))
	}
	// Newest first by created_at (id breaks ties): ids are minted at
	// insert time, so same-millisecond inserts would otherwise order
	// by random suffix instead of insertion order (see #267).
	query := `
		SELECT id, project_id, type, address, domain, reason, notes, created_at
		FROM suppressions WHERE ` + where + ` ORDER BY created_at DESC, id DESC`
	if paginated {
		args = append(args, limit+1)
		query += fmt.Sprintf(" LIMIT $%d", len(args))
	}
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, "", fmt.Errorf("list suppressions: %w", err)
	}
	defer rows.Close()
	var out []Suppression
	for rows.Next() {
		var sup Suppression
		if err := rows.Scan(&sup.ID, &sup.ProjectID, &sup.Type, &sup.Address, &sup.Domain, &sup.Reason, &sup.Notes, &sup.CreatedAt); err != nil {
			return nil, "", fmt.Errorf("scan suppression: %w", err)
		}
		out = append(out, sup)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if paginated && len(out) > limit {
		next = out[limit-1].ID
		out = out[:limit]
	}
	return out, next, nil
}

// SuppressionTypeCounts totals suppressions per type for a project,
// honouring the same q substring rule as the list read but ignoring any
// type filter, so facet chips cover every row rather than loaded pages.
func (s *Store) SuppressionTypeCounts(ctx context.Context, projectID, q string) (map[string]int, error) {
	counts := map[string]int{"bounce": 0, "complaint": 0, "manual": 0}
	where := "project_id = $1"
	args := []any{projectID}
	if q != "" {
		args = append(args, likeContains(q))
		n := len(args)
		where += fmt.Sprintf(" AND (address ILIKE $%d OR domain ILIKE $%d OR reason ILIKE $%d)", n, n, n)
	}
	rows, err := s.db.Query(ctx, `SELECT type, count(*) FROM suppressions WHERE `+where+` GROUP BY type`, args...)
	if err != nil {
		return nil, fmt.Errorf("count suppressions by type: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var typ string
		var n int
		if err := rows.Scan(&typ, &n); err != nil {
			return nil, fmt.Errorf("scan suppression type count: %w", err)
		}
		counts[typ] = n
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return counts, nil
}

func (s *Store) DeleteSuppression(ctx context.Context, projectID, suppressionID string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM suppressions WHERE project_id = $1 AND id = $2`, projectID, suppressionID)
	if err != nil {
		return fmt.Errorf("delete suppression: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func addressDomain(address string) string {
	if i := strings.LastIndexByte(address, '@'); i >= 0 && i+1 < len(address) {
		return strings.ToLower(address[i+1:])
	}
	return ""
}

// SuppressedAddresses returns the matching suppression for each address.
// Exact address entries and domain entries both block; an exact entry wins.
func (s *Store) SuppressedAddresses(ctx context.Context, projectID string, addresses []string) (map[string]Suppression, error) {
	return s.suppressedAddresses(ctx, projectID, nil, addresses)
}

// SuppressionTypesForChannel maps a delivery channel to the suppression
// row types that apply to it. Email-like channels share bounce/complaint/
// manual rows; SMS and voice each key on their own type so one channel's
// suppression never masks (or collides with) another's for the same E.164
// number.
func SuppressionTypesForChannel(channel string) []string {
	switch channel {
	case "sms":
		return []string{"sms"}
	case "voice":
		return []string{"voice"}
	case "email", "":
		return []string{"bounce", "complaint", "manual"}
	default:
		return nil
	}
}

// SuppressedAddressesForChannel is SuppressedAddresses restricted to the
// suppression types that govern one delivery channel. Callers handing off
// to a channel provider must use this so cross-channel rows neither hide a
// block nor leak one.
func (s *Store) SuppressedAddressesForChannel(ctx context.Context, projectID, channel string, addresses []string) (map[string]Suppression, error) {
	return s.suppressedAddresses(ctx, projectID, SuppressionTypesForChannel(channel), addresses)
}

func (s *Store) suppressedAddresses(ctx context.Context, projectID string, types []string, addresses []string) (map[string]Suppression, error) {
	if len(addresses) == 0 {
		return map[string]Suppression{}, nil
	}
	// Fetch only rows that can match one of these addresses: an exact
	// (case-insensitive) address entry or a domain entry for a recipient
	// domain. The partial unique indexes on
	// (project_id, channel, lower(address)) and
	// (project_id, channel, lower(domain)) serve both halves. The Go match
	// below is unchanged, so precedence (exact beats domain) is preserved.
	lowers := make([]string, 0, len(addresses))
	domains := make([]string, 0, len(addresses))
	for _, addr := range addresses {
		lower := strings.ToLower(addr)
		lowers = append(lowers, lower)
		if d := addressDomain(lower); d != "" {
			domains = append(domains, d)
		}
	}
	query := `
		SELECT id, project_id, type, address, domain, reason, notes, created_at
		FROM suppressions WHERE project_id = $1
			AND ((address IS NOT NULL AND lower(address) = ANY($2))
				OR (domain IS NOT NULL AND lower(domain) = ANY($3)))`
	args := []any{projectID, lowers, domains}
	if len(types) > 0 {
		query += ` AND type = ANY($4)`
		args = append(args, types)
	}
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("read suppressions: %w", err)
	}
	defer rows.Close()
	var entries []Suppression
	for rows.Next() {
		var sup Suppression
		if err := rows.Scan(&sup.ID, &sup.ProjectID, &sup.Type, &sup.Address, &sup.Domain, &sup.Reason, &sup.Notes, &sup.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan suppression: %w", err)
		}
		entries = append(entries, sup)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return matchSuppressionEntries(addresses, entries), nil
}

// matchSuppressionEntries applies the exact-address-beats-domain precedence
// over suppression rows already fetched for the recipients.
func matchSuppressionEntries(addresses []string, entries []Suppression) map[string]Suppression {
	out := map[string]Suppression{}
	for _, addr := range addresses {
		lower := strings.ToLower(addr)
		domain := addressDomain(lower)
		var domainHit *Suppression
		for _, sup := range entries {
			if sup.Address != nil && strings.ToLower(*sup.Address) == lower {
				out[addr] = sup
				break
			}
			if sup.Domain != nil && strings.ToLower(*sup.Domain) == domain && domainHit == nil {
				copy := sup
				domainHit = &copy
			}
		}
		if _, ok := out[addr]; !ok && domainHit != nil {
			out[addr] = *domainHit
		}
	}
	return out
}

// GetSuppression reads one suppression by id within a project.
func (s *Store) GetSuppression(ctx context.Context, projectID, suppressionID string) (Suppression, error) {
	var sup Suppression
	err := s.db.QueryRow(ctx, `
		SELECT id, project_id, type, address, domain, reason, notes, created_at
		FROM suppressions WHERE project_id = $1 AND id = $2`, projectID, suppressionID,
	).Scan(&sup.ID, &sup.ProjectID, &sup.Type, &sup.Address, &sup.Domain, &sup.Reason, &sup.Notes, &sup.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Suppression{}, ErrNotFound
	}
	if err != nil {
		return Suppression{}, fmt.Errorf("read suppression: %w", err)
	}
	return sup, nil
}
