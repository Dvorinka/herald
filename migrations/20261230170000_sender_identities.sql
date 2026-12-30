-- +goose Up
CREATE TABLE sender_identities (
    id           TEXT        PRIMARY KEY,
    project_id   TEXT        NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    email        TEXT        NOT NULL,
    display_name TEXT        NOT NULL DEFAULT '',
    reply_to     TEXT        NOT NULL DEFAULT '',
    is_default   BOOLEAN     NOT NULL DEFAULT FALSE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (project_id, email)
);

CREATE INDEX sender_identities_project_idx ON sender_identities (project_id, created_at DESC);
CREATE UNIQUE INDEX sender_identities_one_default_idx ON sender_identities (project_id) WHERE is_default;

-- +goose Down
DROP TABLE sender_identities;
