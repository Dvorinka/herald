-- Widen the inbound_sources type check for generic webhook mapper
-- sources (operator-defined JSON-to-mail field mapping).

-- +goose Up
ALTER TABLE inbound_sources DROP CONSTRAINT inbound_sources_type_check;
ALTER TABLE inbound_sources ADD CONSTRAINT inbound_sources_type_check
    CHECK (type IN ('push', 'smtp', 'provider', 'imap', 'ses', 'mailgun', 'postmark', 'sendgrid', 'jmap', 'graph', 'gmail', 'webhook'));

-- +goose Down
DELETE FROM inbound_sources WHERE type = 'webhook';
ALTER TABLE inbound_sources DROP CONSTRAINT inbound_sources_type_check;
ALTER TABLE inbound_sources ADD CONSTRAINT inbound_sources_type_check
    CHECK (type IN ('push', 'smtp', 'provider', 'imap', 'ses', 'mailgun', 'postmark', 'sendgrid', 'jmap', 'graph', 'gmail'));
