-- Opt-in MJML template source: format "mjml" compiles at render/preview time.
-- +goose Up
ALTER TABLE template_versions ADD COLUMN format text NOT NULL DEFAULT 'html' CHECK (format IN ('html', 'mjml'));

-- +goose Down
ALTER TABLE template_versions DROP COLUMN format;
