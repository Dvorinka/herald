-- Optional expiry for inbound addresses (v1.5 agent inboxes). NULL keeps the
-- address valid indefinitely, matching v0.4 rows.

-- +goose Up
ALTER TABLE inbound_addresses ADD COLUMN expires_at timestamptz;

CREATE INDEX inbound_addresses_expires_at ON inbound_addresses (expires_at)
    WHERE expires_at IS NOT NULL;

-- +goose Down
DROP INDEX inbound_addresses_expires_at;
ALTER TABLE inbound_addresses DROP COLUMN expires_at;
