-- Inbound addresses (v0.4). Registered forms are stored lowercase: a full
-- address, a plus-addressing base, or a wildcard (*@domain).

-- +goose Up
CREATE TABLE inbound_addresses (
    id         text PRIMARY KEY,        -- in_a_...
    project_id text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    address    text NOT NULL,           -- normalized lowercase
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, address)
);

CREATE INDEX inbound_addresses_project_page ON inbound_addresses (project_id, created_at DESC, id DESC);

-- +goose Down
DROP TABLE inbound_addresses;
