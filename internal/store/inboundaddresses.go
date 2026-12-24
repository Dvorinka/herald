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

// InboundAddress is one registered receiving address in a project. Address
// is stored lowercase: a full address, a plus-addressing base
// (invoices@domain), or a wildcard (*@domain).
type InboundAddress struct {
	ID        string
	ProjectID string
	Address   string
	CreatedAt time.Time
	// ExpiresAt, when set, is the moment the address stops matching; nil
	// means no expiry (v0.4 behaviour).
	ExpiresAt *time.Time
}

const inboundAddressColumns = `id, project_id, address, created_at, expires_at`

func scanInboundAddress(row pgx.Row) (InboundAddress, error) {
	var a InboundAddress
	if err := row.Scan(&a.ID, &a.ProjectID, &a.Address, &a.CreatedAt, &a.ExpiresAt); err != nil {
		return InboundAddress{}, err
	}
	return a, nil
}

// CreateInboundAddress inserts one address with no expiry. The caller must
// already have normalized it to lowercase.
func (s *Store) CreateInboundAddress(ctx context.Context, projectID, address string) (InboundAddress, error) {
	return s.CreateInboundAddressWithExpiry(ctx, projectID, address, nil)
}

// CreateInboundAddressWithExpiry inserts one address and its optional
// expiry. The caller must already have normalized the address to lowercase.
func (s *Store) CreateInboundAddressWithExpiry(ctx context.Context, projectID, address string, expiresAt *time.Time) (InboundAddress, error) {
	// An expired row for the same address is dead; remove it before the
	// insert so an address can be registered again after it expired.
	if _, err := s.db.Exec(ctx, `DELETE FROM inbound_addresses WHERE project_id = $1 AND address = $2 AND expires_at IS NOT NULL AND expires_at <= now()`, projectID, address); err != nil {
		return InboundAddress{}, fmt.Errorf("clear expired inbound address: %w", err)
	}
	a := InboundAddress{ID: id.New("in_a"), ProjectID: projectID, Address: address, ExpiresAt: expiresAt}
	if err := s.db.QueryRow(ctx, `
		INSERT INTO inbound_addresses (id, project_id, address, expires_at)
		VALUES ($1, $2, $3, $4) RETURNING created_at`,
		a.ID, projectID, address, expiresAt).Scan(&a.CreatedAt); err != nil {
		if isUniqueViolation(err) {
			return InboundAddress{}, ErrExists
		}
		return InboundAddress{}, fmt.Errorf("create inbound address: %w", err)
	}
	return a, nil
}

func (s *Store) GetInboundAddress(ctx context.Context, projectID, addressID string) (InboundAddress, error) {
	a, err := scanInboundAddress(s.db.QueryRow(ctx, `SELECT `+inboundAddressColumns+` FROM inbound_addresses WHERE project_id = $1 AND id = $2`, projectID, addressID))
	if errors.Is(err, pgx.ErrNoRows) {
		return InboundAddress{}, ErrNotFound
	}
	if err != nil {
		return InboundAddress{}, fmt.Errorf("read inbound address: %w", err)
	}
	return a, nil
}

// ListInboundAddresses returns every address in the project, newest first.
func (s *Store) ListInboundAddresses(ctx context.Context, projectID string) ([]InboundAddress, error) {
	rows, err := s.db.Query(ctx, `SELECT `+inboundAddressColumns+` FROM inbound_addresses
		WHERE project_id = $1 ORDER BY created_at DESC, id DESC`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list inbound addresses: %w", err)
	}
	defer rows.Close()
	var out []InboundAddress
	for rows.Next() {
		a, err := scanInboundAddress(rows)
		if err != nil {
			return nil, fmt.Errorf("scan inbound address: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) DeleteInboundAddress(ctx context.Context, projectID, addressID string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM inbound_addresses WHERE project_id = $1 AND id = $2`, projectID, addressID)
	if err != nil {
		return fmt.Errorf("delete inbound address: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) inboundAddressByValue(ctx context.Context, projectID, address string) (InboundAddress, bool, error) {
	a, err := scanInboundAddress(s.db.QueryRow(ctx, `SELECT `+inboundAddressColumns+` FROM inbound_addresses
		WHERE project_id = $1 AND address = $2 AND (expires_at IS NULL OR expires_at > now())`, projectID, address))
	if errors.Is(err, pgx.ErrNoRows) {
		return InboundAddress{}, false, nil
	}
	if err != nil {
		return InboundAddress{}, false, fmt.Errorf("read inbound address: %w", err)
	}
	return a, true, nil
}

// DeleteExpiredInboundAddresses removes addresses whose expiry has passed.
// Matching already ignores them; the retention sweep keeps the table small.
func (s *Store) DeleteExpiredInboundAddresses(ctx context.Context) (int64, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM inbound_addresses WHERE expires_at IS NOT NULL AND expires_at <= now()`)
	if err != nil {
		return 0, fmt.Errorf("delete expired inbound addresses: %w", err)
	}
	return tag.RowsAffected(), nil
}

// MatchInboundAddress resolves a recipient against the project's registered
// addresses, in precedence order: exact address, then plus-addressing base
// (recipient localpart before '+' matches a registered base@domain), then
// wildcard (*@domain). Comparisons are lowercase.
func (s *Store) MatchInboundAddress(ctx context.Context, projectID, recipient string) (InboundAddress, bool, error) {
	recipient = strings.ToLower(strings.TrimSpace(recipient))
	at := strings.LastIndex(recipient, "@")
	if at <= 0 || at == len(recipient)-1 {
		return InboundAddress{}, false, nil
	}
	if a, ok, err := s.inboundAddressByValue(ctx, projectID, recipient); err != nil || ok {
		return a, ok, err
	}
	local, domain := recipient[:at], recipient[at+1:]
	if plus := strings.Index(local, "+"); plus > 0 {
		if a, ok, err := s.inboundAddressByValue(ctx, projectID, local[:plus]+"@"+domain); err != nil || ok {
			return a, ok, err
		}
	}
	return s.inboundAddressByValue(ctx, projectID, "*@"+domain)
}
