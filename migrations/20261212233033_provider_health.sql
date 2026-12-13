-- Persisted per-provider health (ROADMAP v0.5 provider health dashboard).
-- The failover tracker in the outbox worker is in-memory and per-process
-- (see internal/outbox/health.go), so the API process cannot see its
-- cooldowns. The worker mirrors each handoff outcome onto the provider
-- row: a transient failure increments consecutive_failures, stamps
-- last_failure_at and, at the degradation threshold, sets
-- cooldown_until; a success resets the streak and stamps
-- last_success_at. The in-memory tracker stays authoritative for
-- failover decisions; these columns are its durable mirror for reads.

-- +goose Up
ALTER TABLE providers ADD COLUMN consecutive_failures integer NOT NULL DEFAULT 0
    CHECK (consecutive_failures >= 0);
ALTER TABLE providers ADD COLUMN cooldown_until timestamptz;
ALTER TABLE providers ADD COLUMN last_success_at timestamptz;
ALTER TABLE providers ADD COLUMN last_failure_at timestamptz;

-- +goose Down
ALTER TABLE providers DROP COLUMN last_failure_at;
ALTER TABLE providers DROP COLUMN last_success_at;
ALTER TABLE providers DROP COLUMN cooldown_until;
ALTER TABLE providers DROP COLUMN consecutive_failures;
