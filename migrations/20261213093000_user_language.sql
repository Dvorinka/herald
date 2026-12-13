-- Per-user dashboard language (English + Czech first, ROADMAP v1.0).
-- Stored on user_preferences beside theme/density/timezone; 'en' default
-- keeps upgraded instances behaving exactly as before.

-- +goose Up
ALTER TABLE user_preferences ADD COLUMN language text NOT NULL DEFAULT 'en' CHECK (language IN ('en', 'cs'));

-- +goose Down
ALTER TABLE user_preferences DROP COLUMN language;
