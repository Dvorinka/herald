-- Sending domains and their herald-generated DKIM key. The private key is
-- encrypted with HERALD_SECRET_KEY and is write-only over the API.

-- +goose Up
CREATE TABLE domains (
    id                       text PRIMARY KEY,  -- dom_...
    project_id               text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name                     text NOT NULL,
    status                   text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'verified', 'failing')),
    sending                  boolean NOT NULL DEFAULT true,
    receiving                boolean NOT NULL DEFAULT true,
    provider                 text,
    region                   text,
    dkim_selector            text NOT NULL DEFAULT 'herald',
    dkim_private_encrypted   bytea NOT NULL,
    dkim_public_key          text NOT NULL,
    checked_at               timestamptz,
    created_at               timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, name)
);

CREATE INDEX domains_project ON domains (project_id, name);

-- +goose Down
DROP TABLE domains;
