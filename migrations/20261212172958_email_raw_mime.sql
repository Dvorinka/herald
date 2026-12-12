-- Forward routing action (v0.4): a matching inbound message is re-sent
-- as a normal outbound email. Two schema pieces:
--   * inbound_routes gains the `forward` action (its config rides in
--     the existing action_config jsonb as forward_to), and
--   * emails gains raw_mime so the outbox can hand a forwarded copy to
--     the provider byte for byte (original DKIM signature intact)
--     instead of rebuilding a message from the stored fields. Null for
--     every ordinary send.

-- +goose Up
ALTER TABLE inbound_routes DROP CONSTRAINT inbound_routes_action_check;
ALTER TABLE inbound_routes ADD CONSTRAINT inbound_routes_action_check
    CHECK (action IN ('webhook', 'store', 'drop', 'forward'));

ALTER TABLE emails ADD COLUMN raw_mime bytea;

-- +goose Down
ALTER TABLE emails DROP COLUMN raw_mime;

ALTER TABLE inbound_routes DROP CONSTRAINT inbound_routes_action_check;
ALTER TABLE inbound_routes ADD CONSTRAINT inbound_routes_action_check
    CHECK (action IN ('webhook', 'store', 'drop'));
