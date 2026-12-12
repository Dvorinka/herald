-- +goose Up
-- Event ids are ULID-shaped: two events written in the same millisecond
-- (one transaction, e.g. email.queued then email.attempted) sort randomly by
-- id. seq is the authoritative insertion order for timelines and cursors.
ALTER TABLE events ADD COLUMN seq bigint GENERATED ALWAYS AS IDENTITY;
CREATE UNIQUE INDEX events_project_seq ON events (project_id, seq);
CREATE INDEX events_subject_seq ON events (subject_id, seq);

-- +goose Down
DROP INDEX events_subject_seq;
DROP INDEX events_project_seq;
ALTER TABLE events DROP COLUMN seq;
