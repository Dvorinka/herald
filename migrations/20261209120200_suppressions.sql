-- Suppressions are enforced before provider handoff, whichever transport sends.

-- +goose Up
CREATE TABLE suppressions (
    id         text PRIMARY KEY,              -- sup_...
    project_id text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    type       text NOT NULL CHECK (type IN ('bounce', 'complaint', 'manual')),
    address    text,
    domain     text,
    reason     text NOT NULL,
    notes      text,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((address IS NOT NULL) <> (domain IS NOT NULL))
);

CREATE UNIQUE INDEX suppressions_unique_address ON suppressions (project_id, lower(address)) WHERE address IS NOT NULL;
CREATE UNIQUE INDEX suppressions_unique_domain ON suppressions (project_id, lower(domain)) WHERE domain IS NOT NULL;
CREATE INDEX suppressions_project ON suppressions (project_id, created_at DESC);

-- +goose Down
DROP TABLE suppressions;
