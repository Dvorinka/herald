package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// SendPreflight is the combined accept-time gate read: the sender domain's
// sending switch, the organization monthly quota verdict and the matching
// suppressions for the recipients, in one round trip.
type SendPreflight struct {
	DomainName           string
	DomainStatus         string
	DomainFound          bool
	DomainSending        bool
	OrgQuotaExceeded     bool
	ProjectQuotaExceeded bool
	Suppressions         map[string]Suppression
}

type preflightSuppression struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"project_id"`
	Type      string    `json:"type"`
	Address   *string   `json:"address"`
	Domain    *string   `json:"domain"`
	Reason    string    `json:"reason"`
	Notes     *string   `json:"notes"`
	CreatedAt time.Time `json:"created_at"`
}

// SendPreflight answers the three read-only accept gates in one statement.
// live=false skips the domain-switch and quota branches (test-mode keys are
// exempt from both); suppression matching runs in every mode.
func (s *Store) SendPreflight(ctx context.Context, projectID, senderDomain string, live bool, addresses []string) (SendPreflight, error) {
	lowers := make([]string, 0, len(addresses))
	domains := make([]string, 0, len(addresses))
	for _, addr := range addresses {
		lower := strings.ToLower(addr)
		lowers = append(lowers, lower)
		if d := addressDomain(lower); d != "" {
			domains = append(domains, d)
		}
	}
	var domainName, domainStatus string
	var domainSending, quotaExceeded, projectQuotaExceeded bool
	var supRaw []byte
	err := s.db.QueryRow(ctx, `
		SELECT
			CASE WHEN $5 THEN COALESCE((
				SELECT name FROM domains
				WHERE project_id = $1 AND lower(name) = lower($2)
			), '') ELSE '' END,
			CASE WHEN $5 THEN COALESCE((
				SELECT status FROM domains
				WHERE project_id = $1 AND lower(name) = lower($2)
			), '') ELSE '' END,
			CASE WHEN $5 THEN COALESCE((
				SELECT sending FROM domains
				WHERE project_id = $1 AND lower(name) = lower($2)
			), false) ELSE false END,
			COALESCE((
				SELECT CASE
					WHEN $5 AND o.monthly_message_limit > 0 THEN (
						SELECT count(*) FROM emails e
						JOIN projects p2 ON p2.id = e.project_id
						JOIN projects p3 ON p3.id = $1
						WHERE p2.organization_id = p3.organization_id
						  AND e.mode = 'live'
						  AND e.created_at >= date_trunc('month', now(), 'UTC')
					) >= o.monthly_message_limit
					ELSE false
				END
				FROM projects p
				JOIN organizations o ON o.id = p.organization_id
				WHERE p.id = $1
			), false),
			COALESCE((
				SELECT CASE
					WHEN $5 AND p.monthly_message_limit > 0 THEN (
						SELECT count(*) FROM emails e
						WHERE e.project_id = p.id
						  AND e.mode = 'live'
						  AND e.created_at >= date_trunc('month', now(), 'UTC')
					) >= p.monthly_message_limit
					ELSE false
				END
				FROM projects p
				WHERE p.id = $1
			), false),
			COALESCE((
				SELECT jsonb_agg(jsonb_build_object(
					'id', s.id,
					'project_id', s.project_id,
					'type', s.type,
					'address', s.address,
					'domain', s.domain,
					'reason', s.reason,
					'notes', s.notes,
					'created_at', s.created_at
				))
				FROM suppressions s
				WHERE s.project_id = $1
				  AND ((s.address IS NOT NULL AND lower(s.address) = ANY($3::text[]))
				    OR (s.domain IS NOT NULL AND lower(s.domain) = ANY($4::text[])))
			), '[]'::jsonb)`,
		projectID, senderDomain, lowers, domains, live,
	).Scan(&domainName, &domainStatus, &domainSending, &quotaExceeded, &projectQuotaExceeded, &supRaw)
	if err != nil {
		return SendPreflight{}, fmt.Errorf("send preflight: %w", err)
	}
	var entries []preflightSuppression
	if len(supRaw) > 0 {
		if err := json.Unmarshal(supRaw, &entries); err != nil {
			return SendPreflight{}, fmt.Errorf("send preflight suppressions: %w", err)
		}
	}
	rows := make([]Suppression, 0, len(entries))
	for _, e := range entries {
		rows = append(rows, Suppression{
			ID: e.ID, ProjectID: e.ProjectID, Type: e.Type,
			Address: e.Address, Domain: e.Domain, Reason: e.Reason,
			Notes: e.Notes, CreatedAt: e.CreatedAt,
		})
	}
	return SendPreflight{
		DomainName:           domainName,
		DomainStatus:         domainStatus,
		DomainFound:          domainName != "",
		DomainSending:        domainSending,
		OrgQuotaExceeded:     quotaExceeded,
		ProjectQuotaExceeded: projectQuotaExceeded,
		Suppressions:         matchSuppressionEntries(addresses, rows),
	}, nil
}
