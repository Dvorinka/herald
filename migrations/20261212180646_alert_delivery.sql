-- Threshold alert delivery targets and firing state (ROADMAP v0.5 alerts:
-- complaint rate > 0.1 %, bounce rate > 2 %). The targets live beside the
-- per-project rates from the stats-thresholds migration; alert_states is the
-- evaluator's dedup record: one row per (project, kind), active while a
-- breach is firing, cleared when the rate falls back under its threshold.

-- +goose Up
ALTER TABLE projects ADD COLUMN alert_emails text[] NOT NULL DEFAULT ARRAY[]::text[];
ALTER TABLE projects ADD COLUMN alert_webhook_url text NOT NULL DEFAULT '' CHECK (char_length(alert_webhook_url) <= 2048);

CREATE TABLE alert_states (
    project_id text NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('bounce_rate', 'complaint_rate')),
    fired_at timestamptz NOT NULL,
    cleared_at timestamptz,
    last_rate double precision NOT NULL,
    PRIMARY KEY (project_id, kind)
);

-- +goose Down
DROP TABLE alert_states;
ALTER TABLE projects DROP COLUMN alert_webhook_url;
ALTER TABLE projects DROP COLUMN alert_emails;
