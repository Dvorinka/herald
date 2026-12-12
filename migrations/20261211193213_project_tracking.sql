-- v0.3 tracking: per-project opt-in (privacy by default).

-- +goose Up
ALTER TABLE projects ADD COLUMN tracking_enabled boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE projects DROP COLUMN tracking_enabled;
