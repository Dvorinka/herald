-- +goose Up
-- Manual monthly cost entries shown beside automatic provider spend on
-- the Costs screen. Each row is one recurring monthly cost the operator
-- wants accounted for (hosting, database, monitoring, other).
CREATE TABLE cost_entries (
    id          text PRIMARY KEY,
    project_id  text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    label       text NOT NULL,
    category    text NOT NULL DEFAULT 'other',
    amount_usd  numeric(12, 2) NOT NULL CHECK (amount_usd >= 0),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX cost_entries_project ON cost_entries (project_id, created_at);

-- +goose Down
DROP TABLE cost_entries;
