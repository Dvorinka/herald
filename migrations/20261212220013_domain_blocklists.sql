-- Domain blocklist checks: the daily health checker persists which DNS
-- blocklists a verified sending domain is listed on (blocklisted zones +
-- when it last ran), and the alerts evaluator gains a domain_blocklisted
-- kind delivered like the dns_drift kind.

-- +goose Up
ALTER TABLE domains ADD COLUMN blocklisted text[] NOT NULL DEFAULT '{}';
ALTER TABLE domains ADD COLUMN blocklist_checked_at timestamptz;
ALTER TABLE alert_states DROP CONSTRAINT alert_states_kind_check;
ALTER TABLE alert_states ADD CONSTRAINT alert_states_kind_check CHECK (kind IN ('bounce_rate', 'complaint_rate', 'dns_drift', 'domain_blocklisted'));

-- +goose Down
ALTER TABLE alert_states DROP CONSTRAINT alert_states_kind_check;
ALTER TABLE alert_states ADD CONSTRAINT alert_states_kind_check CHECK (kind IN ('bounce_rate', 'complaint_rate', 'dns_drift'));
ALTER TABLE domains DROP COLUMN blocklist_checked_at;
ALTER TABLE domains DROP COLUMN blocklisted;
