-- Domain health history (v0.5): one snapshot row per daily health-check
-- run per domain, so an operator can see healthy -> drift (or a blocklist
-- listing) -> recovered transitions over time. domains still carries the
-- current state (dns_drift/blocklisted); this table is append-only history.

-- +goose Up
CREATE TABLE domain_health_checks (
    id               text PRIMARY KEY,  -- dhc_...
    project_id       text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    domain_id        text NOT NULL REFERENCES domains (id) ON DELETE CASCADE,
    checked_at       timestamptz NOT NULL,
    dns_drift        boolean NOT NULL,
    records_found    integer,  -- null when the DNS lookup failed this run
    records_required integer NOT NULL,
    blocklisted      text[] NOT NULL DEFAULT '{}',
    created_at       timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX domain_health_checks_domain_page
    ON domain_health_checks (project_id, domain_id, id DESC);

-- +goose Down
DROP TABLE domain_health_checks;
