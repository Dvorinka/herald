-- SMS phase 2: templates (versioned body + variables), scheduled sends,
-- broadcasts/campaigns, and template/broadcast attribution on messages.

-- +goose Up
CREATE TABLE sms_templates (
    id              text PRIMARY KEY,        -- smst_...
    project_id      text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name            text NOT NULL,
    current_version integer NOT NULL DEFAULT 1 CHECK (current_version >= 1),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX sms_templates_project_name ON sms_templates (project_id, name);
CREATE INDEX sms_templates_project_page ON sms_templates (project_id, created_at DESC, id DESC);

CREATE TABLE sms_template_versions (
    template_id text NOT NULL REFERENCES sms_templates (id) ON DELETE CASCADE,
    project_id  text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    version     integer NOT NULL CHECK (version >= 1),
    body        text NOT NULL,
    variables   text[] NOT NULL DEFAULT '{}',
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (template_id, version)
);
CREATE INDEX sms_template_versions_project_page ON sms_template_versions (project_id, template_id, version DESC);

ALTER TABLE sms_messages ADD COLUMN scheduled_at timestamptz;
ALTER TABLE sms_messages ADD COLUMN template_id text;
ALTER TABLE sms_messages ADD COLUMN template_version integer;
ALTER TABLE sms_messages ADD COLUMN variables jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE sms_messages ADD COLUMN broadcast_id text;

ALTER TABLE sms_messages DROP CONSTRAINT IF EXISTS sms_messages_status_check;
ALTER TABLE sms_messages ADD CONSTRAINT sms_messages_status_check
    CHECK (status IN ('queued', 'scheduled', 'sending', 'sent', 'delivered', 'failed', 'suppressed', 'canceled'));
CREATE INDEX sms_messages_scheduled ON sms_messages (scheduled_at) WHERE status = 'scheduled';
CREATE INDEX sms_messages_broadcast ON sms_messages (broadcast_id) WHERE broadcast_id IS NOT NULL;

CREATE TABLE sms_broadcasts (
    id               text PRIMARY KEY,      -- smsbc_...
    project_id       text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name             text NOT NULL,
    body             text NOT NULL,
    template_id      text,
    template_version integer,
    variables        jsonb NOT NULL DEFAULT '{}'::jsonb,
    sender_id        text REFERENCES sms_senders (id) ON DELETE SET NULL,
    status           text NOT NULL DEFAULT 'draft'
                     CHECK (status IN ('draft', 'scheduled', 'sending', 'canceled')),
    scheduled_at     timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sms_broadcasts_project_page ON sms_broadcasts (project_id, created_at DESC, id DESC);
CREATE INDEX sms_broadcasts_due ON sms_broadcasts (scheduled_at) WHERE status = 'scheduled';

CREATE TABLE sms_broadcast_recipients (
    broadcast_id   text NOT NULL REFERENCES sms_broadcasts (id) ON DELETE CASCADE,
    to_number      text NOT NULL,
    status         text NOT NULL DEFAULT 'pending'
                   CHECK (status IN ('pending', 'queued', 'suppressed', 'failed', 'canceled')),
    sms_message_id text,
    detail         text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (broadcast_id, to_number)
);
CREATE INDEX sms_broadcast_recipients_message ON sms_broadcast_recipients (sms_message_id) WHERE sms_message_id IS NOT NULL;

-- +goose Down
DROP TABLE sms_broadcast_recipients;
DROP TABLE sms_broadcasts;
DROP INDEX sms_messages_broadcast;
DROP INDEX sms_messages_scheduled;
UPDATE sms_messages SET status = 'canceled' WHERE status = 'scheduled';
ALTER TABLE sms_messages DROP CONSTRAINT IF EXISTS sms_messages_status_check;
ALTER TABLE sms_messages ADD CONSTRAINT sms_messages_status_check
    CHECK (status IN ('queued', 'sending', 'sent', 'delivered', 'failed', 'suppressed', 'canceled'));
ALTER TABLE sms_messages DROP COLUMN broadcast_id;
ALTER TABLE sms_messages DROP COLUMN variables;
ALTER TABLE sms_messages DROP COLUMN template_version;
ALTER TABLE sms_messages DROP COLUMN template_id;
ALTER TABLE sms_messages DROP COLUMN scheduled_at;
DROP TABLE sms_template_versions;
DROP TABLE sms_templates;
