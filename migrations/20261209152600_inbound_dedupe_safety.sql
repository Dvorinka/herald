-- Message-ID is attacker-controlled, so it cannot discard distinct mail.
-- Byte-identical retries still dedupe by sha256. Transport-shifted copies are
-- stored, marked duplicate, and suppressed only when their end-to-end content
-- fingerprint also matches.

-- +goose Up
ALTER TABLE inbound_messages
    ADD COLUMN dedupe_hash bytea,
    ADD COLUMN duplicate_of text REFERENCES inbound_messages (id) ON DELETE SET NULL;

ALTER TABLE inbound_messages DROP CONSTRAINT inbound_messages_status_check;
ALTER TABLE inbound_messages ADD CONSTRAINT inbound_messages_status_check
    CHECK (status IN ('received', 'parsed', 'failed', 'duplicate'));

DROP INDEX inbound_message_id_dedupe;

CREATE UNIQUE INDEX inbound_equivalence_dedupe
    ON inbound_messages (project_id, message_id, dedupe_hash)
    WHERE message_id IS NOT NULL AND dedupe_hash IS NOT NULL AND duplicate_of IS NULL;

-- +goose Down
DROP INDEX inbound_equivalence_dedupe;

CREATE UNIQUE INDEX inbound_message_id_dedupe
    ON inbound_messages (project_id, message_id)
    WHERE message_id IS NOT NULL;

UPDATE inbound_messages SET status = 'parsed' WHERE status = 'duplicate';

ALTER TABLE inbound_messages DROP CONSTRAINT inbound_messages_status_check;
ALTER TABLE inbound_messages ADD CONSTRAINT inbound_messages_status_check
    CHECK (status IN ('received', 'parsed', 'failed'));

ALTER TABLE inbound_messages
    DROP COLUMN duplicate_of,
    DROP COLUMN dedupe_hash;
