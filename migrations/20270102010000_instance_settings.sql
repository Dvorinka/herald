-- +goose Up
CREATE TABLE instance_settings (
    id text PRIMARY KEY,
    key text NOT NULL UNIQUE,
    value_text text,
    value_encrypted bytea,
    updated_at timestamptz NOT NULL DEFAULT now(),
    updated_by text NOT NULL DEFAULT ''
);

-- +goose Down
DROP TABLE IF EXISTS instance_settings;
