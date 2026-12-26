-- Programmable voice channel: senders, outbound call outbox, inbound calls,
-- and 'voice' DNC suppressions.

-- +goose Up
CREATE TABLE voice_senders (
    id                    text PRIMARY KEY,               -- vcs_...
    project_id            text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    kind                  text NOT NULL CHECK (kind IN ('twilio', 'telnyx', 'plivo', 'http')),
    name                  text NOT NULL,
    enabled               boolean NOT NULL DEFAULT true,
    from_number           text NOT NULL,                  -- E.164 caller ID
    credentials_encrypted bytea,
    config_json           jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX voice_senders_project ON voice_senders (project_id, created_at);

CREATE TABLE voice_calls (
    id               text PRIMARY KEY,                    -- vc_...
    project_id       text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    sender_id        text REFERENCES voice_senders (id) ON DELETE SET NULL,
    to_number        text NOT NULL,
    from_number      text NOT NULL,
    tts_text         text,
    tts_voice        text,
    tts_language     text,
    audio_url        text,
    record           boolean NOT NULL DEFAULT false,
    status           text NOT NULL DEFAULT 'queued'
                     CHECK (status IN ('queued', 'scheduled', 'dialing', 'ringing', 'in_progress', 'completed', 'busy', 'no_answer', 'failed', 'suppressed', 'canceled')),
    attempts         integer NOT NULL DEFAULT 0,
    next_attempt_at  timestamptz NOT NULL DEFAULT now(),
    scheduled_at     timestamptz,
    provider_call_id text,
    duration_seconds integer,
    recording_url    text,
    last_error       text,
    idempotency_key  text,
    idempotency_hash bytea,
    claimed_at       timestamptz,
    started_at       timestamptz,
    answered_at      timestamptz,
    ended_at         timestamptz,
    metadata         jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX voice_calls_idempotency ON voice_calls (project_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE INDEX voice_calls_queue ON voice_calls (status, next_attempt_at, created_at);
CREATE INDEX voice_calls_project_page ON voice_calls (project_id, created_at DESC, id DESC);
CREATE INDEX voice_calls_provider_id ON voice_calls (sender_id, provider_call_id) WHERE provider_call_id IS NOT NULL;

CREATE TABLE voice_inbound_calls (
    id               text PRIMARY KEY,                    -- vcin_...
    project_id       text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    sender_id        text REFERENCES voice_senders (id) ON DELETE SET NULL,
    from_number      text NOT NULL,
    to_number        text NOT NULL,
    provider_call_id text,
    status           text NOT NULL DEFAULT 'completed',
    duration_seconds integer,
    recording_url    text,
    digits           text,
    raw_payload      jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX voice_inbound_calls_project_page ON voice_inbound_calls (project_id, created_at DESC, id DESC);
CREATE UNIQUE INDEX voice_inbound_calls_provider_dedupe ON voice_inbound_calls (sender_id, provider_call_id) WHERE provider_call_id IS NOT NULL;

ALTER TABLE suppressions DROP CONSTRAINT IF EXISTS suppressions_type_check;
ALTER TABLE suppressions ADD CONSTRAINT suppressions_type_check
    CHECK (type IN ('bounce', 'complaint', 'manual', 'sms', 'voice'));

-- +goose Down
DELETE FROM suppressions WHERE type = 'voice';
ALTER TABLE suppressions DROP CONSTRAINT IF EXISTS suppressions_type_check;
ALTER TABLE suppressions ADD CONSTRAINT suppressions_type_check
    CHECK (type IN ('bounce', 'complaint', 'manual', 'sms'));
DROP TABLE voice_inbound_calls;
DROP TABLE voice_calls;
DROP TABLE voice_senders;
