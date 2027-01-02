-- +goose Up
ALTER TABLE projects
    ADD COLUMN require_totp boolean NOT NULL DEFAULT false,
    ADD COLUMN encrypt_bodies_at_rest boolean NOT NULL DEFAULT false,
    ADD COLUMN siem_webhook_url_encrypted bytea,
    ADD COLUMN siem_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN siem_last_seq bigint NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE projects
    DROP COLUMN IF EXISTS siem_last_seq,
    DROP COLUMN IF EXISTS siem_enabled,
    DROP COLUMN IF EXISTS siem_webhook_url_encrypted,
    DROP COLUMN IF EXISTS encrypt_bodies_at_rest,
    DROP COLUMN IF EXISTS require_totp;
