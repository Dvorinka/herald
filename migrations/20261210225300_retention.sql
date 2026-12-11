-- Per-project retention (ROADMAP §4.8). Raw inbound and outbound bodies
-- are nulled by the nightly sweeper once older than their window; metadata,
-- hashes and events are kept. NULL raw = expired by the sweeper.

-- +goose Up
ALTER TABLE projects ADD COLUMN retention_inbound_days integer NOT NULL DEFAULT 90 CHECK (retention_inbound_days >= 0);
ALTER TABLE projects ADD COLUMN retention_outbound_days integer NOT NULL DEFAULT 30 CHECK (retention_outbound_days >= 0);
ALTER TABLE inbound_messages ALTER COLUMN raw DROP NOT NULL;
CREATE INDEX inbound_retention ON inbound_messages (project_id, received_at) WHERE raw IS NOT NULL;
CREATE INDEX emails_retention ON emails (project_id, created_at) WHERE html IS NOT NULL OR text IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS emails_retention;
DROP INDEX IF EXISTS inbound_retention;
ALTER TABLE inbound_messages ALTER COLUMN raw SET NOT NULL;
ALTER TABLE projects DROP COLUMN retention_outbound_days;
ALTER TABLE projects DROP COLUMN retention_inbound_days;
