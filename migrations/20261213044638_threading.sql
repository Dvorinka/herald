-- v0.4 threading: persist outbound RFC 5322 message ids and the inbound
-- reply link derived from In-Reply-To/References. No FK is used: message and
-- event history survives later retention/deletion decisions.

-- +goose Up
ALTER TABLE emails ADD COLUMN message_id text;

UPDATE emails
SET message_id = '<' || id || '@' || lower(regexp_replace(sender, '^.*@([^>@\s]+)>?\s*$', '\1')) || '>'
WHERE message_id IS NULL;

ALTER TABLE emails ALTER COLUMN message_id SET NOT NULL;
CREATE UNIQUE INDEX emails_project_message_id ON emails (project_id, message_id);

-- Every other insert path (fixtures, bulk imports, future writers) must
-- also satisfy the NOT NULL + unique invariant without knowing the
-- message-id convention: fill it from id+sender when unset. The store
-- sets it explicitly (messageid.New); this is the safety net.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION emails_fill_message_id() RETURNS trigger AS $$
BEGIN
    IF NEW.message_id IS NULL OR NEW.message_id = '' THEN
        NEW.message_id := '<' || NEW.id || '@' || lower(regexp_replace(NEW.sender, '^.*@([^>@\s]+)>?\s*$', '\1')) || '>';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
CREATE TRIGGER emails_fill_message_id
    BEFORE INSERT ON emails
    FOR EACH ROW EXECUTE FUNCTION emails_fill_message_id();

ALTER TABLE inbound_messages ADD COLUMN reference_ids text[] NOT NULL DEFAULT '{}';
ALTER TABLE inbound_messages ADD COLUMN replied_email_id text;
CREATE INDEX inbound_messages_replied_email ON inbound_messages (project_id, replied_email_id)
    WHERE replied_email_id IS NOT NULL;

-- +goose Down
DROP TRIGGER emails_fill_message_id ON emails;
DROP FUNCTION emails_fill_message_id();
DROP INDEX inbound_messages_replied_email;
ALTER TABLE inbound_messages DROP COLUMN replied_email_id;
ALTER TABLE inbound_messages DROP COLUMN reference_ids;
DROP INDEX emails_project_message_id;
ALTER TABLE emails DROP COLUMN message_id;
