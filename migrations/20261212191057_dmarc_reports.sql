-- DMARC aggregate (rua) reports (v0.5). Reports arrive as ordinary inbound
-- mail to the rua mailbox with a gzipped XML attachment; the ingest path
-- parses them (see internal/inbound/dmarc.go) and stores one row per report.
-- Records stay a JSONB array on the report row (count, source_ip,
-- envelope_from, header_from, spf, dkim, disposition, policy): enough for
-- the Analytics per-domain totals and top failing sources, without a
-- record table nobody paginates. Dedupe is the unique key below: the same
-- (project, org, report_id) re-ingested is ON CONFLICT DO NOTHING.

-- +goose Up
CREATE TABLE dmarc_reports (
    id            text PRIMARY KEY,           -- dmr_...
    project_id    text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    inbound_id    text REFERENCES inbound_messages (id) ON DELETE SET NULL,
    domain        text NOT NULL,              -- policy_published/domain, lowercased
    org_name      text NOT NULL,              -- report_metadata/org_name
    report_id     text NOT NULL,              -- report_metadata/report_id
    period_start  timestamptz NOT NULL,
    period_end    timestamptz NOT NULL,
    policy        jsonb NOT NULL DEFAULT '{}',
    records       jsonb NOT NULL DEFAULT '[]',
    created_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, org_name, report_id)
);

CREATE INDEX dmarc_reports_project_page
    ON dmarc_reports (project_id, id DESC);

CREATE INDEX dmarc_reports_project_domain_period
    ON dmarc_reports (project_id, domain, period_start DESC, period_end DESC);

-- +goose Down
DROP TABLE dmarc_reports;
