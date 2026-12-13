-- v0.4 custom tracking domain: per-project CNAME hostname + verification
-- state (unset | pending | verified | failed), checked like domain DNS.

-- +goose Up
ALTER TABLE projects ADD COLUMN tracking_domain text;
ALTER TABLE projects ADD COLUMN tracking_domain_status text NOT NULL DEFAULT 'unset'
  CHECK (tracking_domain_status IN ('unset', 'pending', 'verified', 'failed'));
ALTER TABLE projects ADD COLUMN tracking_domain_checked_at timestamptz;

-- +goose Down
ALTER TABLE projects DROP COLUMN tracking_domain_checked_at;
ALTER TABLE projects DROP COLUMN tracking_domain_status;
ALTER TABLE projects DROP COLUMN tracking_domain;
