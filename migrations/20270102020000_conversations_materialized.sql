-- +goose Up
CREATE TABLE conversations (
    id text PRIMARY KEY,
    project_id text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    channel text NOT NULL DEFAULT 'sms',
    peer_address text NOT NULL,
    peer_digits text NOT NULL DEFAULT '',
    sender_id text,
    last_direction text NOT NULL CHECK (last_direction IN ('outbound', 'inbound')),
    last_body text NOT NULL DEFAULT '',
    last_status text,
    last_action text,
    last_at timestamptz NOT NULL,
    last_message_id text NOT NULL DEFAULT '',
    message_count integer NOT NULL DEFAULT 0,
    outbound_count integer NOT NULL DEFAULT 0,
    inbound_count integer NOT NULL DEFAULT 0,
    unread_count integer NOT NULL DEFAULT 0,
    last_read_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, channel, peer_address)
);

CREATE INDEX conversations_project_page ON conversations (project_id, channel, last_at DESC, id DESC);
CREATE INDEX conversations_project_digits ON conversations (project_id, channel, peer_digits);

-- Backfill existing SMS outbound + inbound rows into conversations.
INSERT INTO conversations (
    id, project_id, channel, peer_address, peer_digits, sender_id,
    last_direction, last_body, last_status, last_action, last_at, last_message_id,
    message_count, outbound_count, inbound_count, unread_count
)
WITH all_msgs AS (
    SELECT m.project_id,
           m.to_number AS peer_address,
           regexp_replace(m.to_number, '[^0-9]', '', 'g') AS peer_digits,
           m.sender_id,
           'outbound'::text AS direction,
           m.body,
           m.status::text AS status,
           NULL::text AS action,
           m.created_at AS at,
           m.id
    FROM sms_messages m
    UNION ALL
    SELECT i.project_id,
           i.from_number AS peer_address,
           regexp_replace(i.from_number, '[^0-9]', '', 'g') AS peer_digits,
           i.sender_id,
           'inbound'::text AS direction,
           i.body,
           NULL::text AS status,
           i.action::text AS action,
           COALESCE(i.received_at, i.created_at) AS at,
           i.id
    FROM sms_inbound_messages i
),
counts AS (
    SELECT project_id, peer_address,
           count(*)::int AS message_count,
           count(*) FILTER (WHERE direction = 'outbound')::int AS outbound_count,
           count(*) FILTER (WHERE direction = 'inbound')::int AS inbound_count
    FROM all_msgs
    GROUP BY project_id, peer_address
),
latest AS (
    SELECT DISTINCT ON (project_id, peer_address)
           project_id, peer_address, peer_digits, sender_id,
           direction, body, status, action, at, id
    FROM all_msgs
    ORDER BY project_id, peer_address, at DESC, id DESC
)
SELECT 'conv_' || md5(l.project_id || ':sms:' || l.peer_address),
       l.project_id, 'sms', l.peer_address, l.peer_digits, l.sender_id,
       l.direction, l.body, l.status, l.action, l.at, l.id,
       c.message_count, c.outbound_count, c.inbound_count, c.inbound_count
FROM latest l
JOIN counts c ON c.project_id = l.project_id AND c.peer_address = l.peer_address
ON CONFLICT (project_id, channel, peer_address) DO NOTHING;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION herald_upsert_sms_out_conversation() RETURNS trigger AS $$
BEGIN
    INSERT INTO conversations (
        id, project_id, channel, peer_address, peer_digits, sender_id,
        last_direction, last_body, last_status, last_action, last_at, last_message_id,
        message_count, outbound_count, inbound_count, unread_count, updated_at
    ) VALUES (
        'conv_' || md5(NEW.project_id || ':sms:' || NEW.to_number),
        NEW.project_id, 'sms', NEW.to_number, regexp_replace(NEW.to_number, '[^0-9]', '', 'g'),
        NEW.sender_id, 'outbound', NEW.body, NEW.status::text, NULL, NEW.created_at, NEW.id,
        1, 1, 0, 0, now()
    )
    ON CONFLICT (project_id, channel, peer_address) DO UPDATE SET
        sender_id       = CASE WHEN EXCLUDED.last_at >= conversations.last_at THEN EXCLUDED.sender_id ELSE conversations.sender_id END,
        last_direction  = CASE WHEN EXCLUDED.last_at >= conversations.last_at THEN 'outbound' ELSE conversations.last_direction END,
        last_body       = CASE WHEN EXCLUDED.last_at >= conversations.last_at THEN EXCLUDED.last_body ELSE conversations.last_body END,
        last_status     = CASE WHEN EXCLUDED.last_at >= conversations.last_at THEN EXCLUDED.last_status ELSE conversations.last_status END,
        last_action     = CASE WHEN EXCLUDED.last_at >= conversations.last_at THEN NULL ELSE conversations.last_action END,
        last_at         = GREATEST(conversations.last_at, EXCLUDED.last_at),
        last_message_id = CASE WHEN EXCLUDED.last_at >= conversations.last_at THEN EXCLUDED.last_message_id ELSE conversations.last_message_id END,
        message_count   = conversations.message_count + 1,
        outbound_count  = conversations.outbound_count + 1,
        updated_at      = now();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION herald_upsert_sms_in_conversation() RETURNS trigger AS $$
DECLARE
    msg_at timestamptz;
BEGIN
    msg_at := COALESCE(NEW.received_at, NEW.created_at);
    INSERT INTO conversations (
        id, project_id, channel, peer_address, peer_digits, sender_id,
        last_direction, last_body, last_status, last_action, last_at, last_message_id,
        message_count, outbound_count, inbound_count, unread_count, updated_at
    ) VALUES (
        'conv_' || md5(NEW.project_id || ':sms:' || NEW.from_number),
        NEW.project_id, 'sms', NEW.from_number, regexp_replace(NEW.from_number, '[^0-9]', '', 'g'),
        NEW.sender_id, 'inbound', NEW.body, NULL, NEW.action::text, msg_at, NEW.id,
        1, 0, 1, 1, now()
    )
    ON CONFLICT (project_id, channel, peer_address) DO UPDATE SET
        sender_id       = CASE WHEN EXCLUDED.last_at >= conversations.last_at THEN EXCLUDED.sender_id ELSE conversations.sender_id END,
        last_direction  = CASE WHEN EXCLUDED.last_at >= conversations.last_at THEN 'inbound' ELSE conversations.last_direction END,
        last_body       = CASE WHEN EXCLUDED.last_at >= conversations.last_at THEN EXCLUDED.last_body ELSE conversations.last_body END,
        last_status     = CASE WHEN EXCLUDED.last_at >= conversations.last_at THEN NULL ELSE conversations.last_status END,
        last_action     = CASE WHEN EXCLUDED.last_at >= conversations.last_at THEN EXCLUDED.last_action ELSE conversations.last_action END,
        last_at         = GREATEST(conversations.last_at, EXCLUDED.last_at),
        last_message_id = CASE WHEN EXCLUDED.last_at >= conversations.last_at THEN EXCLUDED.last_message_id ELSE conversations.last_message_id END,
        message_count   = conversations.message_count + 1,
        inbound_count   = conversations.inbound_count + 1,
        unread_count    = conversations.unread_count + 1,
        updated_at      = now();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER trg_sms_messages_conversation
    AFTER INSERT ON sms_messages
    FOR EACH ROW EXECUTE FUNCTION herald_upsert_sms_out_conversation();

CREATE TRIGGER trg_sms_inbound_conversation
    AFTER INSERT ON sms_inbound_messages
    FOR EACH ROW EXECUTE FUNCTION herald_upsert_sms_in_conversation();

-- +goose Down
DROP TRIGGER IF EXISTS trg_sms_inbound_conversation ON sms_inbound_messages;
DROP TRIGGER IF EXISTS trg_sms_messages_conversation ON sms_messages;
DROP FUNCTION IF EXISTS herald_upsert_sms_in_conversation();
DROP FUNCTION IF EXISTS herald_upsert_sms_out_conversation();
DROP TABLE IF EXISTS conversations;
