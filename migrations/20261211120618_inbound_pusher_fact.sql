-- Who pushed each inbound message (ui.md section 3.4 aside facts). Both
-- columns nullable: rows stored before this migration, dashboard-session
-- pushes and transports without an HTTP peer or key identity carry no
-- pusher fact. The key name is resolved by join at read time, so renames
-- and revocations show through without a snapshot column; the peer IP is
-- the TCP peer herald accepted the push from (a proxy's address when
-- herald sits behind one), never a forwarded header.

-- +goose Up
ALTER TABLE inbound_messages ADD COLUMN pusher_api_key_id text REFERENCES api_keys (id) ON DELETE SET NULL;
ALTER TABLE inbound_messages ADD COLUMN pusher_ip text;

-- +goose Down
-- +goose StatementBegin
ALTER TABLE inbound_messages DROP COLUMN IF EXISTS pusher_ip;
ALTER TABLE inbound_messages DROP COLUMN IF EXISTS pusher_api_key_id;
-- +goose StatementEnd
