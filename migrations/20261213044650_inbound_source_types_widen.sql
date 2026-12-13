-- The sendgrid inbound migration (20261213042039) replaced the
-- inbound_sources type check with a list written before the
-- mailgun/postmark source types landed; widen it to the full merged
-- set so mailgun/postmark inserts pass once both migrations ran.

-- +goose Up
ALTER TABLE inbound_sources DROP CONSTRAINT inbound_sources_type_check;
ALTER TABLE inbound_sources ADD CONSTRAINT inbound_sources_type_check
    CHECK (type IN ('push', 'smtp', 'provider', 'imap', 'ses', 'mailgun', 'postmark', 'sendgrid'));

-- +goose Down
ALTER TABLE inbound_sources DROP CONSTRAINT inbound_sources_type_check;
ALTER TABLE inbound_sources ADD CONSTRAINT inbound_sources_type_check
    CHECK (type IN ('push', 'smtp', 'provider', 'imap', 'ses', 'mailgun', 'postmark'));
