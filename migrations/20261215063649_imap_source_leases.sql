-- +goose Up
-- Single-owner renewable Postgres lease per IMAP source (Council 2 #3):
-- exactly one replica polls a mailbox at a time. lease_gen fences
-- stale owners; cred_version fences OAuth refresh-token persistence
-- against concurrent credential edits.
ALTER TABLE inbound_sources
    ADD COLUMN lease_owner   text,
    ADD COLUMN lease_until   timestamptz,
    ADD COLUMN lease_gen     bigint NOT NULL DEFAULT 0,
    ADD COLUMN cred_version  bigint NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE inbound_sources
    DROP COLUMN lease_owner,
    DROP COLUMN lease_until,
    DROP COLUMN lease_gen,
    DROP COLUMN cred_version;
