package store

import (
	"context"
	"fmt"
)

// Id-prefix lookups backing GET /v1/search (ui.md section 7: "with
// id-prefix detection"). The caller validates and normalises the prefix
// (a known id type prefix plus Crockford base32 body characters), so the
// LIKE pattern carries no wildcards beyond the trailing one appended here.

func (s *Store) EmailsByIDPrefix(ctx context.Context, projectID, prefix string, limit int) ([]Email, error) {
	rows, err := s.db.Query(ctx, `SELECT `+emailColumns+` FROM emails WHERE project_id = $1 AND id LIKE $2 ORDER BY id DESC LIMIT $3`, projectID, prefix+"%", limit)
	if err != nil {
		return nil, fmt.Errorf("search emails by id prefix: %w", err)
	}
	defer rows.Close()
	var out []Email
	for rows.Next() {
		e, err := s.scanEmail(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) InboundByIDPrefix(ctx context.Context, projectID, prefix string, limit int) ([]InboundMessage, error) {
	rows, err := s.db.Query(ctx, `SELECT `+inboundColumns+` FROM inbound_messages WHERE project_id = $1 AND id LIKE $2 ORDER BY id DESC LIMIT $3`, projectID, prefix+"%", limit)
	if err != nil {
		return nil, fmt.Errorf("search inbound by id prefix: %w", err)
	}
	defer rows.Close()
	var out []InboundMessage
	for rows.Next() {
		m, err := scanInbound(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) SuppressionsByIDPrefix(ctx context.Context, projectID, prefix string, limit int) ([]Suppression, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id, project_id, type, address, domain, reason, notes, created_at
		FROM suppressions WHERE project_id = $1 AND id LIKE $2 ORDER BY id DESC LIMIT $3`, projectID, prefix+"%", limit)
	if err != nil {
		return nil, fmt.Errorf("search suppressions by id prefix: %w", err)
	}
	defer rows.Close()
	var out []Suppression
	for rows.Next() {
		var sup Suppression
		if err := rows.Scan(&sup.ID, &sup.ProjectID, &sup.Type, &sup.Address, &sup.Domain, &sup.Reason, &sup.Notes, &sup.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan suppression: %w", err)
		}
		out = append(out, sup)
	}
	return out, rows.Err()
}

func (s *Store) DomainsByIDPrefix(ctx context.Context, projectID, prefix string, limit int) ([]Domain, error) {
	rows, err := s.db.Query(ctx, `SELECT `+domainColumns+` FROM domains WHERE project_id = $1 AND id LIKE $2 ORDER BY name LIMIT $3`, projectID, prefix+"%", limit)
	if err != nil {
		return nil, fmt.Errorf("search domains by id prefix: %w", err)
	}
	defer rows.Close()
	var out []Domain
	for rows.Next() {
		d, err := scanDomain(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
