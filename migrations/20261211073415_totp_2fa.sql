-- Optional authenticator-app TOTP per dashboard user. Secrets are sealed
-- with HERALD_SECRET_KEY (pending until enrollment is confirmed); recovery
-- codes exist only as SHA-256 hashes, like session and API-key tokens.

-- +goose Up
ALTER TABLE users
    ADD COLUMN totp_secret_enc  bytea,
    ADD COLUMN totp_pending_enc bytea,
    ADD COLUMN totp_enabled_at  timestamptz,
    ADD COLUMN totp_last_step   bigint NOT NULL DEFAULT 0;

CREATE TABLE user_recovery_codes (
    user_id    text NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    code_hash  bytea NOT NULL,             -- SHA-256 of the normalized code
    created_at timestamptz NOT NULL DEFAULT now(),
    used_at    timestamptz,
    PRIMARY KEY (user_id, code_hash)
);

-- +goose Down
DROP TABLE user_recovery_codes;
ALTER TABLE users
    DROP COLUMN totp_secret_enc,
    DROP COLUMN totp_pending_enc,
    DROP COLUMN totp_enabled_at,
    DROP COLUMN totp_last_step;
