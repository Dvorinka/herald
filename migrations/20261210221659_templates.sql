-- Stored templates with immutable versions. A send renders one version into
-- the email row itself (subject/body plus template_id and the resolved
-- version), so editing or deleting a template never rewrites sent mail.

-- +goose Up
CREATE TABLE templates (
    id              text PRIMARY KEY,        -- tp_...
    project_id      text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name            text NOT NULL,
    current_version integer NOT NULL DEFAULT 1 CHECK (current_version >= 1),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX templates_project_name ON templates (project_id, name);
CREATE INDEX templates_project_page ON templates (project_id, created_at DESC, id DESC);

CREATE TABLE template_versions (
    template_id text NOT NULL REFERENCES templates (id) ON DELETE CASCADE,
    project_id  text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    version     integer NOT NULL CHECK (version >= 1),
    subject     text NOT NULL,
    html        text,
    text        text,
    variables   text[] NOT NULL DEFAULT '{}', -- placeholder names, first-use order
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (template_id, version)
);

CREATE INDEX template_versions_project_page ON template_versions (project_id, template_id, version DESC);

-- The rendered result of a template send. Plain values, deliberately no
-- foreign key: deleting a template must not erase the link from history.
ALTER TABLE emails
    ADD COLUMN template_id text,
    ADD COLUMN template_version integer,
    ADD COLUMN variables jsonb NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE emails
    DROP COLUMN variables,
    DROP COLUMN template_version,
    DROP COLUMN template_id;

DROP TABLE template_versions;
DROP TABLE templates;
