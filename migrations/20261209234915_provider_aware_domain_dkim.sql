-- Provider-managed DKIM domains do not have herald-generated key material.
-- Existing rows keep their keys; this only permits new rows to omit them.

-- +goose Up
ALTER TABLE domains
    ALTER COLUMN dkim_private_encrypted DROP NOT NULL,
    ALTER COLUMN dkim_public_key DROP NOT NULL;

-- +goose Down
ALTER TABLE domains
    ALTER COLUMN dkim_private_encrypted SET NOT NULL,
    ALTER COLUMN dkim_public_key SET NOT NULL;
