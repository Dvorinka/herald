-- +goose Up
-- Existing body retention windows must never opt a project into file deletion.
ALTER TABLE projects ADD COLUMN expire_attachments boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE projects DROP COLUMN expire_attachments;
