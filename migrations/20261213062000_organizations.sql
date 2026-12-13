-- +goose Up
-- Organizations above projects (v1.0): a grouping for agencies running many
-- projects. Membership is people-only (no API-key access); projects keep
-- their own memberships and API keys untouched — an organization is a
-- grouping and a membership roster, not a new access path to project data.
CREATE TABLE organizations (
    id         text PRIMARY KEY,
    name       text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 120),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE organization_memberships (
    organization_id text NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    user_id         text NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role            text NOT NULL CHECK (role IN ('owner', 'admin', 'member')),
    created_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (organization_id, user_id)
);
CREATE INDEX organization_memberships_user ON organization_memberships (user_id);

ALTER TABLE projects ADD COLUMN organization_id text REFERENCES organizations (id) ON DELETE SET NULL;
CREATE INDEX projects_organization ON projects (organization_id);

-- +goose Down
ALTER TABLE projects DROP COLUMN organization_id;
DROP TABLE organization_memberships;
DROP TABLE organizations;
