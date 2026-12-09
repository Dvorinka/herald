-- Webhook secret rotation keeps the replaced secret valid for a bounded grace
-- window. Both secrets stay encrypted at rest; only their expiry is visible.

-- +goose Up
ALTER TABLE webhook_endpoints
    ADD COLUMN previous_secret_encrypted bytea,
    ADD COLUMN previous_secret_expires_at timestamptz;

-- +goose Down
ALTER TABLE webhook_endpoints
    DROP COLUMN previous_secret_expires_at,
    DROP COLUMN previous_secret_encrypted;
