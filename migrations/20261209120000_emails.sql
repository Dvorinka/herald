-- Outbound messages are the outbox. They exist before the first provider
-- attempt, so a crash mid-send is a retry, never a loss.

-- +goose Up
CREATE TABLE emails (
    id                  text PRIMARY KEY,       -- em_...
    project_id          text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    status              text NOT NULL CHECK (status IN ('scheduled', 'queued', 'sending', 'sent', 'delayed', 'delivered', 'bounced', 'complained', 'failed', 'suppressed', 'canceled')),
    sender              text NOT NULL,
    subject             text NOT NULL,
    html                text,
    text                text,
    reply_to            text,
    headers             jsonb NOT NULL DEFAULT '{}',
    tags                jsonb NOT NULL DEFAULT '{}',
    attachments         jsonb NOT NULL DEFAULT '[]', -- shape reserved for v0.2; sending attachments is not implemented yet
    provider            text,
    provider_message_id text,
    attempts            integer NOT NULL DEFAULT 0,
    next_attempt_at     timestamptz NOT NULL DEFAULT now(),
    scheduled_at        timestamptz,
    last_error          text,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    sent_at             timestamptz,
    last_event_at       timestamptz
);

CREATE TABLE email_recipients (
    email_id text NOT NULL REFERENCES emails (id) ON DELETE CASCADE,
    kind     text NOT NULL CHECK (kind IN ('to', 'cc', 'bcc')),
    address  text NOT NULL,
    status   text NOT NULL DEFAULT 'queued',
    PRIMARY KEY (email_id, kind, address)
);

CREATE INDEX email_recipients_address ON email_recipients (lower(address));

CREATE TABLE idempotency_keys (
    project_id text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    key        text NOT NULL,
    body_hash  bytea NOT NULL,
    email_id   text NOT NULL REFERENCES emails (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (project_id, key)
);

CREATE INDEX emails_project_page ON emails (project_id, created_at DESC, id DESC);
CREATE INDEX emails_outbox ON emails (status, next_attempt_at) WHERE status IN ('scheduled', 'queued', 'sending');

-- +goose Down
DROP TABLE idempotency_keys;
DROP TABLE email_recipients;
DROP TABLE emails;
