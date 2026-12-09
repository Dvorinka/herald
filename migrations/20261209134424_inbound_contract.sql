-- The v0.1 inbound contract stores structured header recipients and dedupes
-- retries by either byte hash or Message-ID.

-- +goose Up
ALTER TABLE inbound_messages
    ADD COLUMN mail_to text[] NOT NULL DEFAULT '{}',
    ADD COLUMN mail_cc text[] NOT NULL DEFAULT '{}';

CREATE UNIQUE INDEX inbound_message_id_dedupe
    ON inbound_messages (project_id, message_id)
    WHERE message_id IS NOT NULL;

-- +goose Down
DROP INDEX inbound_message_id_dedupe;

ALTER TABLE inbound_messages
    DROP COLUMN mail_cc,
    DROP COLUMN mail_to;
