-- Cross-channel OTP verification challenges (email, sms, voice).
-- Only HMAC-SHA256(secretKey, salt || ":" || code) and the random salt are
-- stored; plaintext verification codes are never persisted.

-- +goose Up
CREATE TABLE verifications (
    id           text PRIMARY KEY,           -- ver_...
    project_id   text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    mode         text NOT NULL DEFAULT 'live' CHECK (mode IN ('live', 'test')),
    channel      text NOT NULL CHECK (channel IN ('email', 'sms', 'voice')),
    recipient    text NOT NULL,
    code_hash    bytea NOT NULL,
    code_salt    bytea NOT NULL,
    status       text NOT NULL DEFAULT 'pending'
                 CHECK (status IN ('pending', 'verified', 'failed', 'expired', 'canceled')),
    attempts     integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    max_attempts integer NOT NULL DEFAULT 5 CHECK (max_attempts BETWEEN 1 AND 10),
    message_id   text,
    metadata     jsonb NOT NULL DEFAULT '{}'::jsonb,
    expires_at   timestamptz NOT NULL,
    verified_at  timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX verifications_project_page ON verifications (project_id, mode, created_at DESC, id DESC);
CREATE INDEX verifications_rate_limit ON verifications (project_id, mode, channel, recipient, created_at DESC);

-- +goose Down
DROP TABLE verifications;
