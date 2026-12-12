-- v0.3 per-project theming for the hosted preference center and
-- unsubscribe pages: an accent color and a sender display name. Both
-- nullable; null keeps the default unbranded rendering.

-- +goose Up
ALTER TABLE projects ADD COLUMN brand_color text;
ALTER TABLE projects ADD COLUMN brand_name text;

-- +goose Down
ALTER TABLE projects DROP COLUMN brand_color;
ALTER TABLE projects DROP COLUMN brand_name;
