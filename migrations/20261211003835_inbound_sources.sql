-- Inbound sources (v0.2). One row per way mail enters a project: a push
-- endpoint with its own token, the SMTP MX listener, a provider webhook, or
-- an IMAP mailbox poller. Non-secret routing fields are columns;
-- mailbox/provider secrets live in one AES-GCM blob
-- (credentials_encrypted, sealed with HERALD_SECRET_KEY) and are write-only
-- over the API. Push sources authenticate with a per-source token instead:
-- herald stores only its SHA-256 (token_hash) and a display prefix, and the
-- plaintext is shown once, at creation or rotation. The cursor column is
-- the transport's resume position (IMAP UIDVALIDITY/UID); transports own it.

-- +goose Up
CREATE TABLE inbound_sources (
    id                      text PRIMARY KEY,  -- src_...
    project_id              text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    domain_id               text REFERENCES domains (id) ON DELETE SET NULL,
    name                    text NOT NULL,
    type                    text NOT NULL CHECK (type IN ('push', 'smtp', 'provider', 'imap')),
    enabled                 boolean NOT NULL DEFAULT true,
    host                    text,
    port                    integer CHECK (port IS NULL OR port BETWEEN 1 AND 65535),
    username                text,
    credentials_encrypted   bytea NOT NULL DEFAULT '',
    token_hash              bytea UNIQUE,
    token_prefix            text,
    cursor                  text NOT NULL DEFAULT '',
    last_used_at            timestamptz,
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, name)
);

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE
    existing integer;
BEGIN
    SELECT count(*) INTO existing FROM inbound_sources;
    IF existing > 0 THEN
        RAISE EXCEPTION 'cannot roll back inbound_sources: % inbound source row(s) hold encrypted credentials and push tokens that rollback would destroy', existing;
    END IF;
END $$;
-- +goose StatementEnd

DROP TABLE inbound_sources;
