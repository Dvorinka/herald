-- Per-user dashboard preferences (theme, density, time zone). One row per
-- user; a missing row means the defaults. Session auth only, never project
-- scoped: these belong to the signed-in user, not to an API key.

-- +goose Up
CREATE TABLE user_preferences (
    user_id    text PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    theme      text NOT NULL DEFAULT 'system' CHECK (theme IN ('system', 'light', 'dark')),
    density    text NOT NULL DEFAULT 'comfortable' CHECK (density IN ('comfortable', 'compact')),
    timezone   text NOT NULL DEFAULT '' CHECK (char_length(timezone) <= 64),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE user_preferences;
