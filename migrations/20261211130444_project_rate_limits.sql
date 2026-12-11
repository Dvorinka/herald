-- Per-project rate-limit overrides (docs/api.md "Rate limits"): nullable
-- columns on projects. NULL keeps the instance default from
-- HERALD_RATE_LIMIT_KEY_PER_MINUTE / HERALD_RATE_LIMIT_PROJECT_PER_MINUTE;
-- 0 disables that bucket for the project; a positive value replaces the
-- instance default. Existing projects carry no override.

-- +goose Up
ALTER TABLE projects ADD COLUMN rate_limit_key_per_minute integer CHECK (rate_limit_key_per_minute >= 0);
ALTER TABLE projects ADD COLUMN rate_limit_project_per_minute integer CHECK (rate_limit_project_per_minute >= 0);

-- +goose Down
-- +goose StatementBegin
ALTER TABLE projects DROP COLUMN IF EXISTS rate_limit_project_per_minute;
ALTER TABLE projects DROP COLUMN IF EXISTS rate_limit_key_per_minute;
-- +goose StatementEnd
