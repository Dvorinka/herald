-- Project usage limits: monthly email cap, per-project SMS/voice daily caps
-- and the monthly usage alert threshold (percent of a configured cap).

-- +goose Up
ALTER TABLE projects
    ADD COLUMN monthly_message_limit integer NOT NULL DEFAULT 0 CHECK (monthly_message_limit BETWEEN 0 AND 100000000),
    ADD COLUMN sms_daily_limit       integer NOT NULL DEFAULT 0 CHECK (sms_daily_limit BETWEEN 0 AND 100000),
    ADD COLUMN voice_daily_limit     integer NOT NULL DEFAULT 0 CHECK (voice_daily_limit BETWEEN 0 AND 100000),
    ADD COLUMN usage_alert_percent   integer NOT NULL DEFAULT 0 CHECK (usage_alert_percent BETWEEN 0 AND 100);

ALTER TABLE alert_states DROP CONSTRAINT alert_states_kind_check;
ALTER TABLE alert_states ADD CONSTRAINT alert_states_kind_check
    CHECK (kind IN ('bounce_rate', 'complaint_rate', 'dns_drift', 'domain_blocklisted', 'usage_limit'));

-- +goose Down
DELETE FROM alert_states WHERE kind = 'usage_limit';
ALTER TABLE alert_states DROP CONSTRAINT alert_states_kind_check;
ALTER TABLE alert_states ADD CONSTRAINT alert_states_kind_check
    CHECK (kind IN ('bounce_rate', 'complaint_rate', 'dns_drift', 'domain_blocklisted'));
ALTER TABLE projects
    DROP COLUMN monthly_message_limit,
    DROP COLUMN sms_daily_limit,
    DROP COLUMN voice_daily_limit,
    DROP COLUMN usage_alert_percent;
