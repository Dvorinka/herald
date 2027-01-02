-- +goose Up
ALTER TABLE webhook_endpoints
  ADD COLUMN payload_format text NOT NULL DEFAULT 'herald',
  ADD COLUMN custom_headers_encrypted bytea;

-- +goose Down
ALTER TABLE webhook_endpoints
  DROP COLUMN custom_headers_encrypted,
  DROP COLUMN payload_format;
