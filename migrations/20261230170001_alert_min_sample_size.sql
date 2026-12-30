-- +goose Up
ALTER TABLE projects
    ADD COLUMN alert_min_sample_size INT NOT NULL DEFAULT 50;

-- +goose Down
ALTER TABLE projects
    DROP COLUMN alert_min_sample_size;
