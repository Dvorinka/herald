-- granular tracking controls: each kind of collection is an explicit opt-in
-- (privacy by default). Existing projects that enabled tracking before this
-- migration keep their prior choice (open, click, metadata); plaintext
-- starts off.

-- +goose Up
ALTER TABLE projects ADD COLUMN tracking_open boolean NOT NULL DEFAULT false;
ALTER TABLE projects ADD COLUMN tracking_click boolean NOT NULL DEFAULT false;
ALTER TABLE projects ADD COLUMN tracking_plaintext boolean NOT NULL DEFAULT false;
ALTER TABLE projects ADD COLUMN tracking_metadata boolean NOT NULL DEFAULT false;
UPDATE projects SET tracking_open = tracking_enabled,
                    tracking_click = tracking_enabled,
                    tracking_metadata = tracking_enabled
 WHERE tracking_enabled;

-- +goose Down
ALTER TABLE projects DROP COLUMN tracking_metadata;
ALTER TABLE projects DROP COLUMN tracking_plaintext;
ALTER TABLE projects DROP COLUMN tracking_click;
ALTER TABLE projects DROP COLUMN tracking_open;
