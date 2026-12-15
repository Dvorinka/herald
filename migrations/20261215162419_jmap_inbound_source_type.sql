-- Widen the inbound_sources type check for jmap pull sources. The
-- JMAP client and sync poller shipped in #339 without source wiring;
-- the jmppoll loop drains jmap sources through the same
-- store-before-cursor and lease discipline as the IMAP poller.

-- +goose Up
ALTER TABLE inbound_sources DROP CONSTRAINT inbound_sources_type_check;
ALTER TABLE inbound_sources ADD CONSTRAINT inbound_sources_type_check
    CHECK (type IN ('push', 'smtp', 'provider', 'imap', 'ses', 'mailgun', 'postmark', 'sendgrid', 'jmap'));

-- +goose Down
DELETE FROM inbound_sources WHERE type = 'jmap';
ALTER TABLE inbound_sources DROP CONSTRAINT inbound_sources_type_check;
ALTER TABLE inbound_sources ADD CONSTRAINT inbound_sources_type_check
    CHECK (type IN ('push', 'smtp', 'provider', 'imap', 'ses', 'mailgun', 'postmark', 'sendgrid'));
