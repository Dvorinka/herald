-- The API key that sent each email (ui.md §3.3 aside fact). Nullable: rows
-- stored before this migration and sends made by a dashboard session carry
-- no key identity. Keys are revoked, never deleted; SET NULL only guards a
-- genuine key-row removal. The name is resolved by join at read time, so
-- renames and revocations show through without a snapshot column.

-- +goose Up
ALTER TABLE emails ADD COLUMN api_key_id text REFERENCES api_keys (id) ON DELETE SET NULL;

-- +goose Down
-- +goose StatementBegin
ALTER TABLE emails DROP COLUMN IF EXISTS api_key_id;
-- +goose StatementEnd
