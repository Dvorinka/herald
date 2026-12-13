-- Dashboard locale preference (en/cs; empty means the browser's language).
-- Mirrors theme/density: one row per user, server value wins over localStorage.

-- +goose Up
ALTER TABLE user_preferences ADD COLUMN locale text NOT NULL DEFAULT '' CHECK (locale IN ('', 'en', 'cs'));

-- +goose Down
ALTER TABLE user_preferences DROP COLUMN locale;
