-- The tables every feature shares. Each feature (send, inbound, suppressions,
-- webhooks, domains) adds its own tables in its own migration.

-- +goose Up
CREATE TABLE projects (
    id         text PRIMARY KEY,                -- prj_...
    slug       text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9-]{1,63}$'),
    name       text NOT NULL CHECK (name <> ''),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE api_keys (
    id           text PRIMARY KEY,              -- key_...
    project_id   text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name         text NOT NULL,
    prefix       text NOT NULL,                 -- the start of the key, safe to show: hk_live_ab12
    hash         bytea NOT NULL UNIQUE,         -- SHA-256 of the key; the key itself is never stored
    scopes       text[] NOT NULL CHECK (cardinality(scopes) > 0),
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    revoked_at   timestamptz
);

CREATE INDEX api_keys_project ON api_keys (project_id);

-- Immutable log of everything that happens (ROADMAP.md 4.5). The timeline,
-- webhook fan-out and stats all read from here.
CREATE TABLE events (
    id           text PRIMARY KEY,              -- ev_...
    project_id   text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    type         text NOT NULL,                 -- email.sent, inbound.received, ... (ROADMAP.md 9)
    subject_type text NOT NULL,                 -- email | inbound | domain | webhook_endpoint
    subject_id   text NOT NULL,
    data         jsonb NOT NULL DEFAULT '{}',
    created_at   timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX events_subject ON events (subject_id, created_at);

-- +goose Down
DROP TABLE events;
DROP TABLE api_keys;
DROP TABLE projects;
