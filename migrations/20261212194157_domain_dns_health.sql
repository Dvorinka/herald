-- Domain health: the daily DNS checker persists per-domain drift state
-- (dns_drift + when it last ran) beside the verify-time checked_at, and the
-- alerts evaluator gains a dns_drift kind delivered like the threshold kinds.

-- +goose Up
ALTER TABLE domains ADD COLUMN dns_drift boolean NOT NULL DEFAULT false;
ALTER TABLE domains ADD COLUMN dns_checked_at timestamptz;
ALTER TABLE alert_states DROP CONSTRAINT alert_states_kind_check;
ALTER TABLE alert_states ADD CONSTRAINT alert_states_kind_check CHECK (kind IN ('bounce_rate', 'complaint_rate', 'dns_drift'));

-- +goose Down
ALTER TABLE alert_states DROP CONSTRAINT alert_states_kind_check;
ALTER TABLE alert_states ADD CONSTRAINT alert_states_kind_check CHECK (kind IN ('bounce_rate', 'complaint_rate'));
ALTER TABLE domains DROP COLUMN dns_checked_at;
ALTER TABLE domains DROP COLUMN dns_drift;
