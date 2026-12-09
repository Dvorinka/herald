-- Signed outbound webhooks. Secrets are encrypted at rest and never returned
-- after creation; deliveries are the retry outbox.

-- +goose Up
CREATE TABLE webhook_endpoints (
    id               text PRIMARY KEY,        -- we_...
    project_id       text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    url              text NOT NULL,
    description      text NOT NULL DEFAULT '',
    events           text[] NOT NULL CHECK (cardinality(events) > 0),
    secret_encrypted bytea NOT NULL,
    status           text NOT NULL DEFAULT 'enabled' CHECK (status IN ('enabled', 'failing', 'disabled')),
    failing_since    timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX webhook_endpoints_project ON webhook_endpoints (project_id);

CREATE TABLE webhook_deliveries (
    id              text PRIMARY KEY,         -- wd_...
    project_id      text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    endpoint_id     text NOT NULL REFERENCES webhook_endpoints (id) ON DELETE CASCADE,
    event_id        text NOT NULL REFERENCES events (id) ON DELETE CASCADE,
    event_type      text NOT NULL,
    status          text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'retrying', 'delivered', 'failed')),
    request_body    text NOT NULL,
    response_body   text,
    attempts        jsonb NOT NULL DEFAULT '[]',
    max_attempts    integer NOT NULL DEFAULT 8,
    next_attempt_at timestamptz DEFAULT now(),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX webhook_deliveries_due ON webhook_deliveries (status, next_attempt_at) WHERE status IN ('pending', 'retrying');
CREATE INDEX webhook_deliveries_endpoint ON webhook_deliveries (endpoint_id, created_at DESC, id DESC);

-- +goose Down
DROP TABLE webhook_deliveries;
DROP TABLE webhook_endpoints;
