-- Dashboard session auth: users, their sessions, and project memberships.
-- API keys stay the machine credential; sessions are the human one.

-- +goose Up
CREATE TABLE users (
    id            text PRIMARY KEY,               -- usr_...
    name          text NOT NULL CHECK (name <> ''),
    email         text NOT NULL CHECK (email <> ''),
    password_hash text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX users_email ON users (lower(email));

CREATE TABLE sessions (
    id           text PRIMARY KEY,                -- ses_...
    user_id      text NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash   bytea NOT NULL UNIQUE,           -- SHA-256 of the cookie token; the token itself is never stored
    csrf_hash    bytea NOT NULL,                  -- SHA-256 of this session's CSRF token, sent back as X-Herald-CSRF
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    last_seen_at timestamptz,
    revoked_at   timestamptz
);

CREATE INDEX sessions_user ON sessions (user_id);

CREATE TABLE project_memberships (
    project_id text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    user_id    text NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role       text NOT NULL CHECK (role IN ('owner', 'admin', 'developer', 'viewer')),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, user_id)
);

CREATE INDEX project_memberships_user ON project_memberships (user_id);

-- +goose Down
DROP TABLE project_memberships;
DROP TABLE sessions;
DROP TABLE users;
