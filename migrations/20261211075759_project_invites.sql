-- Pending project invites: a named email, a role, and an expiry. Only the
-- SHA-256 of the invite token is stored (like session and API-key tokens);
-- the token itself is shown once at creation and never recoverable.
-- Accepted and revoked invites stay as audit rows; accepting one creates
-- the user (when the email has no account) and the membership atomically.

-- +goose Up
CREATE TABLE project_invites (
    id          text PRIMARY KEY,               -- inv_...
    project_id  text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    email       text NOT NULL CHECK (email <> ''),
    role        text NOT NULL CHECK (role IN ('owner', 'admin', 'developer', 'viewer')),
    token_hash  bytea NOT NULL UNIQUE,          -- SHA-256 of the invite token
    invited_by  text NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    expires_at  timestamptz NOT NULL,
    accepted_at timestamptz,
    revoked_at  timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- One live invite per email per project. Expired pending invites are
-- revoked by the create path so they free this slot; accepted and revoked
-- rows never hold it.
CREATE UNIQUE INDEX project_invites_pending_email
    ON project_invites (project_id, lower(email))
    WHERE accepted_at IS NULL AND revoked_at IS NULL;

CREATE INDEX project_invites_project ON project_invites (project_id);

-- +goose Down
DROP TABLE project_invites;
