-- The events partitioning rebuild (20261213050823) ran after the audit
-- actor_ip migration (20261213045542) and recreated events without
-- that column, silently dropping it. Re-add it on the partitioned
-- parent (propagates to partitions); IF NOT EXISTS keeps this a no-op
-- on any database whose events table kept the column.

-- +goose Up
ALTER TABLE events ADD COLUMN IF NOT EXISTS actor_ip text;

-- +goose Down
ALTER TABLE events DROP COLUMN IF EXISTS actor_ip;
