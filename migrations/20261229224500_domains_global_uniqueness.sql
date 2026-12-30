-- Domain names are globally unique across projects. Before this migration
-- only (project_id, name) was unique, so the same name could be claimed by
-- more than one tenant. Normalize stored names (lowercase, trimmed, trailing
-- dot removed), keep the oldest row when duplicates already exist, and
-- enforce uniqueness at the database boundary.

-- +goose Up
UPDATE domains
SET name = rtrim(lower(btrim(name)), '.')
WHERE name <> rtrim(lower(btrim(name)), '.');

DELETE FROM domains d
USING domains keep
WHERE d.name = keep.name
  AND (keep.created_at < d.created_at OR (keep.created_at = d.created_at AND keep.id < d.id));

CREATE UNIQUE INDEX domains_name_unique ON domains (name);

-- +goose Down
DROP INDEX IF EXISTS domains_name_unique;
