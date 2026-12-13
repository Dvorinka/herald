-- Mailgun and Postmark inbound source types (v0.4). A `mailgun` source
-- receives Mailgun Routes multipart posts at /v1/inbound/mailgun/{token}
-- and authenticates them with its sealed signing_key; a `postmark`
-- source receives Postmark inbound JSON webhooks at
-- /v1/inbound/postmark/{token} and optionally authenticates them with
-- its sealed HTTP Basic Auth pair. Both authenticate with a per-source
-- token like a push source. Only the type check widens.

-- +goose Up
ALTER TABLE inbound_sources DROP CONSTRAINT inbound_sources_type_check;
ALTER TABLE inbound_sources ADD CONSTRAINT inbound_sources_type_check
    CHECK (type IN ('push', 'smtp', 'provider', 'imap', 'ses', 'mailgun', 'postmark'));

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE
    existing integer;
BEGIN
    SELECT count(*) INTO existing FROM inbound_sources WHERE type IN ('mailgun', 'postmark');
    IF existing > 0 THEN
        RAISE EXCEPTION 'cannot roll back mailgun_postmark_inbound_source_types: % mailgun/postmark inbound source row(s) exist', existing;
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE inbound_sources DROP CONSTRAINT inbound_sources_type_check;
ALTER TABLE inbound_sources ADD CONSTRAINT inbound_sources_type_check
    CHECK (type IN ('push', 'smtp', 'provider', 'imap', 'ses'));
