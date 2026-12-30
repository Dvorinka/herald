-- Tracking consent ledger, server-side link table and deliverability
-- snapshots. Privacy by default: the consent gate is off until a project
-- turns it on, and every tracking kind stays an explicit project opt-in.

-- +goose Up
ALTER TABLE projects ADD COLUMN tracking_require_consent boolean NOT NULL DEFAULT false;

CREATE TABLE contact_consents (
    id text PRIMARY KEY,
    project_id text NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    contact_id text NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
    purpose text NOT NULL CHECK (purpose IN ('tracking.open', 'tracking.click', 'tracking.profile', 'marketing.email', 'marketing.sms')),
    status text NOT NULL CHECK (status IN ('granted', 'refused', 'withdrawn')),
    source text NOT NULL DEFAULT '',
    evidence jsonb NOT NULL DEFAULT '{}'::jsonb,
    recorded_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX contact_consents_latest ON contact_consents (project_id, contact_id, purpose, recorded_at DESC);

CREATE TABLE tracking_links (
    id text PRIMARY KEY,
    project_id text NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    subject_type text NOT NULL CHECK (subject_type IN ('email', 'sms_message', 'push_message')),
    subject_id text NOT NULL,
    channel text NOT NULL,
    target_url text NOT NULL,
    target_url_hash text NOT NULL,
    label text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, subject_type, subject_id, target_url_hash, label)
);
CREATE INDEX tracking_links_subject ON tracking_links (project_id, subject_type, subject_id);

CREATE TABLE deliverability_reports (
    id text PRIMARY KEY,
    project_id text NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    domain text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('postmaster', 'seed')),
    period_start timestamptz NOT NULL,
    period_end timestamptz NOT NULL,
    source text NOT NULL DEFAULT '',
    summary jsonb NOT NULL DEFAULT '{}'::jsonb,
    payload jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX deliverability_reports_domain ON deliverability_reports (project_id, domain, kind, period_end DESC);

-- +goose Down
DROP TABLE deliverability_reports;
DROP TABLE tracking_links;
DROP TABLE contact_consents;
ALTER TABLE projects DROP COLUMN tracking_require_consent;
