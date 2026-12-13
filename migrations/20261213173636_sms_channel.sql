-- +goose Up
-- SMS sending channel: senders (provider rows + Android devices) and the
-- message outbox. Android senders authenticate with a per-sender device
-- token (hash only, shown once) like inbound sources; provider credentials
-- live in the sealed credentials_encrypted blob.
CREATE TABLE sms_senders (
    id                    text PRIMARY KEY,               -- smsnd_...
    project_id            text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    kind                  text NOT NULL CHECK (kind IN ('twilio', 'http', 'android')),
    name                  text NOT NULL,
    enabled               boolean NOT NULL DEFAULT true,
    from_number           text,                           -- E.164 or sender-id; NULL for android
    credentials_encrypted bytea,
    config_json           jsonb NOT NULL DEFAULT '{}'::jsonb,
    token_hash            bytea,                          -- android only
    token_prefix          text,                           -- android only
    last_seen_at          timestamptz,
    last_sent_at          timestamptz,                    -- last completed send (interval gate)
    battery_percent       integer,
    signal_dbm            integer,
    app_version           text,
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sms_senders_project_kind ON sms_senders (project_id, created_at);
CREATE UNIQUE INDEX sms_senders_token_hash ON sms_senders (token_hash) WHERE token_hash IS NOT NULL;

CREATE TABLE sms_messages (
    id                  text PRIMARY KEY,                 -- sms_...
    project_id          text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    sender_id           text REFERENCES sms_senders (id) ON DELETE SET NULL,
    to_number           text NOT NULL,                    -- E.164, normalized at the API
    body                text NOT NULL,
    status              text NOT NULL DEFAULT 'queued'
                        CHECK (status IN ('queued', 'sending', 'sent', 'delivered', 'failed', 'suppressed', 'canceled')),
    attempts            integer NOT NULL DEFAULT 0,
    next_attempt_at     timestamptz NOT NULL DEFAULT now(),
    provider_message_id text,
    last_error          text,
    idempotency_key     text,
    idempotency_hash    bytea,
    claimed_at          timestamptz,                      -- device/provider lease start
    sent_at             timestamptz,
    metadata            jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX sms_messages_idempotency ON sms_messages (project_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE INDEX sms_messages_queue ON sms_messages (sender_id, status, next_attempt_at, created_at);
CREATE INDEX sms_messages_project ON sms_messages (project_id, created_at DESC);

-- Suppressions gain the 'sms' type: address holds the E.164 number.
ALTER TABLE suppressions DROP CONSTRAINT IF EXISTS suppressions_type_check;
ALTER TABLE suppressions ADD CONSTRAINT suppressions_type_check
    CHECK (type IN ('bounce', 'complaint', 'manual', 'sms'));

-- +goose Down
DELETE FROM suppressions WHERE type = 'sms';
ALTER TABLE suppressions DROP CONSTRAINT IF EXISTS suppressions_type_check;
ALTER TABLE suppressions ADD CONSTRAINT suppressions_type_check
    CHECK (type IN ('bounce', 'complaint', 'manual'));
DROP TABLE sms_messages;
DROP TABLE sms_senders;
