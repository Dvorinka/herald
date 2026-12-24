-- Direct-delivery warm-up schedules: opt-in per-source-IP or per-recipient-domain
-- daily send caps that ramp from initial_cap toward max_cap by daily_increment
-- per UTC day from start_date. direct_warmup_usage holds the atomic daily
-- counter (one row per schedule and UTC day) so caps reset naturally at
-- midnight without a background reset job.
-- +goose Up
CREATE TABLE direct_warmup_schedules (
    id              text PRIMARY KEY,              -- wus_...
    project_id      text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    scope           text NOT NULL CHECK (scope IN ('ip', 'domain')),
    target          text NOT NULL,                 -- source IP or recipient domain
    start_date      date NOT NULL,
    initial_cap     integer NOT NULL CHECK (initial_cap >= 0),
    daily_increment integer NOT NULL DEFAULT 1 CHECK (daily_increment >= 0),
    max_cap         integer NOT NULL CHECK (max_cap > 0 AND max_cap >= initial_cap),
    enabled         boolean NOT NULL DEFAULT true,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX direct_warmup_schedules_target ON direct_warmup_schedules (project_id, scope, target);

CREATE TABLE direct_warmup_usage (
    schedule_id text NOT NULL REFERENCES direct_warmup_schedules (id) ON DELETE CASCADE,
    day         date NOT NULL,
    sent_count  integer NOT NULL DEFAULT 0 CHECK (sent_count >= 0),
    PRIMARY KEY (schedule_id, day)
);

-- +goose Down
DROP TABLE direct_warmup_usage;
DROP TABLE direct_warmup_schedules;
