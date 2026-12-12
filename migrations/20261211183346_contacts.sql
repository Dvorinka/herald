-- Audience contacts (v0.3). One row per address per project is the identity
-- broadcasts, segments and topics build on; properties stay free-form JSONB.

-- +goose Up
CREATE TABLE contacts (
    id            text PRIMARY KEY,        -- ct_...
    project_id    text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    email_address text NOT NULL,           -- normalized lowercase mailbox
    properties    jsonb NOT NULL DEFAULT '{}',
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, email_address)
);

CREATE INDEX contacts_project_page ON contacts (project_id, created_at DESC, id DESC);

-- +goose Down
DROP TABLE contacts;
