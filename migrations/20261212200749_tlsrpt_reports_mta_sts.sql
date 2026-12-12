-- TLS-RPT reports (v0.5, RFC 8460) and the MTA-STS hosting switch on domains.
-- Reports arrive as ordinary inbound mail to the domain's tlsrpt mailbox with
-- a .json/.json.gz attachment; the ingest path parses them (see
-- internal/inbound/tlsrpt.go) and stores one row per policy entry in the
-- report (a report file can carry several policies, usually one per domain).
-- Failures stay a JSONB array on the report row (sending/receiving MTA IPs,
-- MX host, result type): enough for per-report failure counts by result type,
-- without a failure table nobody paginates. Dedupe is the unique key below:
-- the same (project, org, report_id, policy_domain) re-ingested is
-- ON CONFLICT DO NOTHING. Reports that omit report-id get a period-synthesized
-- id at parse time (the DMARC ingest does the same), so the key always applies.
-- mta_sts_mode is the MTA-STS policy hosting switch for receiving domains:
-- 'off' (no policy served), 'testing' or 'enforce' (served at
-- GET /v1/domains/{id}/mta-sts.txt for the operator to publish via proxy).

-- +goose Up
CREATE TABLE tlsrpt_reports (
    id            text PRIMARY KEY,           -- tlr_...
    project_id    text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    inbound_id    text REFERENCES inbound_messages (id) ON DELETE SET NULL,
    policy_domain text NOT NULL,              -- policies[].policy/policy-domain, lowercased
    org_name      text NOT NULL,              -- organization-name
    report_id     text NOT NULL,              -- report-id, or period-synthesized when omitted
    period_start  timestamptz NOT NULL,       -- date-range/start-datetime
    period_end    timestamptz NOT NULL,       -- date-range/end-datetime
    policy_string jsonb NOT NULL DEFAULT '[]', -- policies[].policy/policy-string
    failures      jsonb NOT NULL DEFAULT '[]',
    created_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, org_name, report_id, policy_domain)
);

CREATE INDEX tlsrpt_reports_project_page
    ON tlsrpt_reports (project_id, id DESC);

CREATE INDEX tlsrpt_reports_project_domain_period
    ON tlsrpt_reports (project_id, policy_domain, period_start DESC, period_end DESC);

ALTER TABLE domains
    ADD COLUMN mta_sts_mode text NOT NULL DEFAULT 'off'
        CHECK (mta_sts_mode IN ('off', 'testing', 'enforce'));

-- +goose Down
ALTER TABLE domains DROP COLUMN mta_sts_mode;
DROP TABLE tlsrpt_reports;
