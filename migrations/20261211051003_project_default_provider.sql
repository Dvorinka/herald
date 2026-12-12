-- Project default outbound provider (v0.2, ROADMAP section 4.3 step 3).
-- A project may name one of its provider rows as the default: sends whose
-- sending domain selects no provider of its own go through it before the
-- instance env provider. RESTRICT keeps a provider that still serves as a
-- project default from disappearing silently; the API refuses with a
-- clear provider_in_use error first.

-- +goose Up
ALTER TABLE projects
    ADD COLUMN default_provider_id text REFERENCES providers (id) ON DELETE RESTRICT;

-- +goose Down
ALTER TABLE projects DROP COLUMN default_provider_id;
