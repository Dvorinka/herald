-- +goose Up
ALTER TABLE user_preferences
  ADD COLUMN ui_prefs jsonb NOT NULL DEFAULT '{}'::jsonb;

-- +goose Down
ALTER TABLE user_preferences
  DROP COLUMN ui_prefs;
