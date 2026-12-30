-- Per-domain tracking overrides (nullable = inherit the project setting)
-- and a per-domain custom tracking host. Also records the project-level
-- consent flag already present on projects; no new table is added.

-- +goose Up
ALTER TABLE domains ADD COLUMN tracking_open boolean;
ALTER TABLE domains ADD COLUMN tracking_click boolean;
ALTER TABLE domains ADD COLUMN tracking_plaintext boolean;
ALTER TABLE domains ADD COLUMN tracking_metadata boolean;
ALTER TABLE domains ADD COLUMN tracking_require_consent boolean;
ALTER TABLE domains ADD COLUMN tracking_domain text;
ALTER TABLE domains ADD COLUMN tracking_domain_status text NOT NULL DEFAULT 'unset';
ALTER TABLE domains ADD COLUMN tracking_domain_checked_at timestamptz;

-- +goose Down
ALTER TABLE domains DROP COLUMN tracking_domain_checked_at;
ALTER TABLE domains DROP COLUMN tracking_domain_status;
ALTER TABLE domains DROP COLUMN tracking_domain;
ALTER TABLE domains DROP COLUMN tracking_require_consent;
ALTER TABLE domains DROP COLUMN tracking_metadata;
ALTER TABLE domains DROP COLUMN tracking_plaintext;
ALTER TABLE domains DROP COLUMN tracking_click;
ALTER TABLE domains DROP COLUMN tracking_open;
