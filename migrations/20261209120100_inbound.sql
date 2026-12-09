-- Raw inbound MIME is committed before any source is acknowledged. The raw
-- column is the v0.1 store; object storage replaces the pointer in v0.2.

-- +goose Up
CREATE TABLE inbound_messages (
    id                  text PRIMARY KEY,       -- in_...
    project_id          text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    status              text NOT NULL CHECK (status IN ('received', 'parsed', 'failed')),
    source              text NOT NULL,          -- push first; smtp/provider/imap implement the same accept path later
    envelope_recipients text[] NOT NULL CHECK (cardinality(envelope_recipients) > 0),
    mail_from           text,
    subject             text,
    message_id          text,
    in_reply_to         text,
    header_date         timestamptz,
    headers             jsonb NOT NULL DEFAULT '[]',
    size_bytes          integer NOT NULL CHECK (size_bytes >= 0),
    sha256              bytea NOT NULL,
    raw                 bytea NOT NULL,
    parse_error         text,
    received_at         timestamptz NOT NULL DEFAULT now(),
    processed_at        timestamptz
);

CREATE INDEX inbound_project_page ON inbound_messages (project_id, received_at DESC, id DESC);
CREATE UNIQUE INDEX inbound_dedupe ON inbound_messages (project_id, sha256);

-- +goose Down
DROP TABLE inbound_messages;
