-- Audience contacts. Custom properties live in JSONB on the contact itself:
-- segments and topics build on the same object without a property EAV join.

-- +goose Up
CREATE TABLE contacts (
    id          text PRIMARY KEY,        -- con_...
    project_id  text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    email       text NOT NULL CHECK (email <> ''),
    properties  jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(properties) = 'object'),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX contacts_project_email ON contacts (project_id, email);
CREATE INDEX contacts_project_page ON contacts (project_id, id DESC);

-- +goose Down
DROP TABLE contacts;
