-- +goose Up
-- Push notifications channel (WebPush): browser subscriptions and the
-- message outbox. A subscription's endpoint + keys grant send capability,
-- so the keys are treated as credentials: they live in the sealed
-- keys_encrypted blob (like provider credentials), never in plaintext
-- columns, and the API never returns them. push_messages.subscription_id
-- is ON DELETE SET NULL so deleting a subscription keeps terminal history.
CREATE TABLE push_subscriptions (
    id               text PRIMARY KEY,               -- pushsub_...
    project_id       text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    endpoint         text NOT NULL,                  -- push service URL (unique per project)
    keys_encrypted   bytea NOT NULL,                 -- sealed {p256dh, auth}
    user_agent       text,
    status           text NOT NULL DEFAULT 'active'
                     CHECK (status IN ('active', 'gone')),
    last_used_at     timestamptz,                    -- last successful send
    expires_at       timestamptz,                    -- when the browser reported expiry, if any
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX push_subscriptions_project_endpoint ON push_subscriptions (project_id, endpoint);
CREATE INDEX push_subscriptions_project ON push_subscriptions (project_id, created_at DESC);

CREATE TABLE push_messages (
    id                  text PRIMARY KEY,            -- push_...
    project_id          text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    subscription_id     text REFERENCES push_subscriptions (id) ON DELETE SET NULL,
    title               text NOT NULL,
    body                text NOT NULL,
    url                 text,                        -- deep link opened on click
    status              text NOT NULL DEFAULT 'queued'
                        CHECK (status IN ('queued', 'sending', 'sent', 'failed', 'canceled')),
    attempts            integer NOT NULL DEFAULT 0,
    next_attempt_at     timestamptz NOT NULL DEFAULT now(),
    provider_message_id text,                        -- push service Location/id on 2xx
    last_error          text,
    idempotency_key     text,
    idempotency_hash    bytea,
    claimed_at          timestamptz,
    sent_at             timestamptz,
    metadata            jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX push_messages_idempotency ON push_messages (project_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE INDEX push_messages_queue ON push_messages (status, next_attempt_at, created_at);
CREATE INDEX push_messages_project ON push_messages (project_id, created_at DESC);

-- +goose Down
DROP TABLE push_messages;
DROP TABLE push_subscriptions;
