-- Widen the inbound_sources type check for Microsoft Graph pull
-- sources (messages/delta sync, mirroring the JMAP pull source).

-- +goose Up
ALTER TABLE inbound_sources DROP CONSTRAINT inbound_sources_type_check;
ALTER TABLE inbound_sources ADD CONSTRAINT inbound_sources_type_check
    CHECK (type IN ('push', 'smtp', 'provider', 'imap', 'ses', 'mailgun', 'postmark', 'sendgrid', 'jmap', 'graph'));

-- +goose Down
DELETE FROM inbound_sources WHERE type = 'graph';
ALTER TABLE inbound_sources DROP CONSTRAINT inbound_sources_type_check;
ALTER TABLE inbound_sources ADD CONSTRAINT inbound_sources_type_check
    CHECK (type IN ('push', 'smtp', 'provider', 'imap', 'ses', 'mailgun', 'postmark', 'sendgrid', 'jmap'));
