-- Enterprise identity binding, durable audit trail and GDPR erasure support.
-- audit_records deliberately has NO foreign key on project_id or
-- organization_id: the hash-chained trail must survive deletion of the
-- project it describes.

-- +goose Up
CREATE TABLE user_oidc_identities (
    id            text PRIMARY KEY,          -- oid_...
    user_id       text NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    issuer        text NOT NULL,
    subject       text NOT NULL,
    email         text,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_login_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (issuer, subject),
    UNIQUE (user_id, issuer)
);

CREATE TABLE audit_records (
    seq             bigserial UNIQUE NOT NULL,
    id              text PRIMARY KEY,        -- aud_...
    organization_id text,
    project_id      text,
    actor_type      text NOT NULL DEFAULT '',
    actor_id        text NOT NULL DEFAULT '',
    actor_name      text NOT NULL DEFAULT '',
    actor_ip        text NOT NULL DEFAULT '',
    action          text NOT NULL,
    resource_type   text NOT NULL DEFAULT '',
    resource_id     text NOT NULL DEFAULT '',
    details         jsonb NOT NULL DEFAULT '{}'::jsonb,
    prev_hash       bytea NOT NULL,
    record_hash     bytea NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX audit_records_project_seq ON audit_records (project_id, seq DESC);
CREATE INDEX audit_records_org_seq ON audit_records (organization_id, seq DESC);

-- +goose Down
DROP TABLE audit_records;
DROP TABLE user_oidc_identities;
