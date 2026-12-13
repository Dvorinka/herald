-- +goose Up
-- Native mobile push senders (FCM/APNs) behind the push outbox. A null
-- sender_id on push_messages/push_subscriptions is the instance WebPush
-- (VAPID) path; a non-null sender routes delivery through that sender
-- row. Provider credentials live in the sealed credentials_encrypted
-- blob (like sms_senders), never returned by the API.
CREATE TABLE push_senders (
    id                    text PRIMARY KEY,               -- pushsnd_...
    project_id            text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    kind                  text NOT NULL CHECK (kind IN ('fcm', 'apns')),
    name                  text NOT NULL,
    enabled               boolean NOT NULL DEFAULT true,
    credentials_encrypted bytea,
    config_json           jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX push_senders_project_kind ON push_senders (project_id, created_at);

ALTER TABLE push_subscriptions ADD COLUMN sender_id text REFERENCES push_senders (id) ON DELETE SET NULL;
CREATE INDEX push_subscriptions_sender ON push_subscriptions (sender_id) WHERE sender_id IS NOT NULL;
ALTER TABLE push_messages ADD COLUMN sender_id text REFERENCES push_senders (id) ON DELETE SET NULL;
CREATE INDEX push_messages_sender ON push_messages (sender_id, status, next_attempt_at) WHERE sender_id IS NOT NULL;

-- +goose Down
ALTER TABLE push_messages DROP COLUMN sender_id;
ALTER TABLE push_subscriptions DROP COLUMN sender_id;
DROP TABLE push_senders;
