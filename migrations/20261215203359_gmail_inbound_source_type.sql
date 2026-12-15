-- Widen the inbound_sources type check for Gmail API pull sources
-- (history-based sync, mirroring the Graph pull source).

-- +goose Up
ALTER TABLE inbound_sources DROP CONSTRAINT inbound_sources_type_check;
ALTER TABLE inbound_sources ADD CONSTRAINT inbound_sources_type_check
    CHECK (type IN ('push', 'smtp', 'provider', 'imap', 'ses', 'mailgun', 'postmark', 'sendgrid', 'jmap', 'graph', 'gmail'));

-- +goose Down
DELETE FROM inbound_sources WHERE type = 'gmail';
ALTER TABLE inbound_sources DROP CONSTRAINT inbound_sources_type_check;
ALTER TABLE inbound_sources ADD CONSTRAINT inbound_sources_type_check
    CHECK (type IN ('push', 'smtp', 'provider', 'imap', 'ses', 'mailgun', 'postmark', 'sendgrid', 'jmap', 'graph'));
