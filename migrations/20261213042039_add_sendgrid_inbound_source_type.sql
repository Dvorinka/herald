-- SendGrid inbound source type (v0.4). A `sendgrid` source receives
-- SendGrid Inbound Parse posts at its token endpoint and may carry an
-- optional ECDSA public key (sealed with the other credentials) that
-- verifies the Inbound Parse signature; its token authenticates like a
-- push/ses source. Only the type check widens.

-- +goose Up
ALTER TABLE inbound_sources DROP CONSTRAINT inbound_sources_type_check;
ALTER TABLE inbound_sources ADD CONSTRAINT inbound_sources_type_check
    CHECK (type IN ('push', 'smtp', 'provider', 'imap', 'ses', 'sendgrid'));

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE
    existing integer;
BEGIN
    SELECT count(*) INTO existing FROM inbound_sources WHERE type = 'sendgrid';
    IF existing > 0 THEN
        RAISE EXCEPTION 'cannot roll back add_sendgrid_inbound_source_type: % sendgrid inbound source row(s) exist', existing;
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE inbound_sources DROP CONSTRAINT inbound_sources_type_check;
ALTER TABLE inbound_sources ADD CONSTRAINT inbound_sources_type_check
    CHECK (type IN ('push', 'smtp', 'provider', 'imap', 'ses'));
