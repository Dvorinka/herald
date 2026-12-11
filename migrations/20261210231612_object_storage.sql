-- Object storage pointers for bodies that used to live in bytea: raw inbound
-- MIME and outbound attachment contents. Exactly one home per row is the
-- application's invariant (bytea written in postgres mode, pointer in s3
-- mode); `herald storage-migrate` moves existing bytea rows across and
-- `herald storage-migrate reverse` moves object-backed rows back. A row
-- with both NULL is a body retention has expired (v0.2 sweeper), so no
-- cross-column constraint is declared here.

-- +goose Up
ALTER TABLE inbound_messages ADD COLUMN blob_key text;
ALTER TABLE inbound_messages ALTER COLUMN raw DROP NOT NULL;
ALTER TABLE email_attachments ADD COLUMN content_key text;
ALTER TABLE email_attachments ALTER COLUMN content DROP NOT NULL;

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM inbound_messages WHERE blob_key IS NOT NULL)
       OR EXISTS (SELECT 1 FROM email_attachments WHERE content_key IS NOT NULL) THEN
        RAISE EXCEPTION 'cannot roll back object storage while object-backed bodies exist; migrate them back to bytea first with `herald storage-migrate reverse`';
    END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE email_attachments DROP COLUMN content_key;
ALTER TABLE email_attachments ALTER COLUMN content SET NOT NULL;
ALTER TABLE inbound_messages DROP COLUMN blob_key;
ALTER TABLE inbound_messages ALTER COLUMN raw SET NOT NULL;
