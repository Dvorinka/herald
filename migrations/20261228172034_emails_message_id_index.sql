-- +goose Up
CREATE INDEX IF NOT EXISTS emails_message_id_created_at ON emails (message_id, created_at DESC);

-- +goose Down
DROP INDEX IF EXISTS emails_message_id_created_at;
