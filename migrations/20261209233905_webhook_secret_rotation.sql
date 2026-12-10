-- Webhook secret rotation keeps every replaced secret valid for its own
-- bounded grace window. Secrets stay encrypted at rest; only the latest expiry
-- is visible on the endpoint.

-- +goose Up
ALTER TABLE webhook_endpoints
    ADD COLUMN previous_secret_expires_at timestamptz;

CREATE TABLE webhook_endpoint_previous_secrets (
    id               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    endpoint_id      text NOT NULL REFERENCES webhook_endpoints (id) ON DELETE CASCADE,
    secret_encrypted bytea NOT NULL,
    expires_at       timestamptz NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX webhook_endpoint_previous_secrets_active
    ON webhook_endpoint_previous_secrets (endpoint_id, expires_at);

-- +goose Down
DROP TABLE webhook_endpoint_previous_secrets;
ALTER TABLE webhook_endpoints
    DROP COLUMN previous_secret_expires_at;
