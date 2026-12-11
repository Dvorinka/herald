-- Per-domain outbound providers (v0.2). A provider row holds the non-secret
-- routing fields in columns and every credential in one AES-GCM blob
-- (credentials_encrypted, sealed with HERALD_SECRET_KEY), write-only over
-- the API. A domain selects at most one provider; without a selection it
-- uses the instance provider from the environment, as in v0.1.

-- +goose Up
CREATE TABLE providers (
    id                   text PRIMARY KEY,  -- pv_...
    project_id           text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name                 text NOT NULL,
    type                 text NOT NULL CHECK (type IN ('ses', 'smtp')),
    region               text,
    host                 text,
    port                 integer CHECK (port IS NULL OR port BETWEEN 1 AND 65535),
    security             text CHECK (security IS NULL OR security IN ('starttls', 'tls', 'none')),
    helo                 text,
    credentials_encrypted bytea NOT NULL,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, name)
);

ALTER TABLE domains
    ADD COLUMN provider_id text REFERENCES providers (id) ON DELETE RESTRICT;

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE
    existing integer;
BEGIN
    SELECT count(*) INTO existing FROM providers;
    IF existing > 0 THEN
        RAISE EXCEPTION 'cannot roll back providers: % provider row(s) hold encrypted credentials that rollback would destroy', existing;
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE domains DROP COLUMN provider_id;
DROP TABLE providers;
