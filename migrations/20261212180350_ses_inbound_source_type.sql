-- SES inbound source type (v0.4). A `ses` source receives SES receipt-rule
-- notifications over SNS and reads the raw message SES stored in S3 with its
-- own encrypted AWS credentials; its SNS endpoint authenticates with a
-- per-source token like a push source. Only the type check widens.

-- +goose Up
ALTER TABLE inbound_sources DROP CONSTRAINT inbound_sources_type_check;
ALTER TABLE inbound_sources ADD CONSTRAINT inbound_sources_type_check
    CHECK (type IN ('push', 'smtp', 'provider', 'imap', 'ses'));

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE
    existing integer;
BEGIN
    SELECT count(*) INTO existing FROM inbound_sources WHERE type = 'ses';
    IF existing > 0 THEN
        RAISE EXCEPTION 'cannot roll back ses_inbound_source_type: % ses inbound source row(s) exist', existing;
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE inbound_sources DROP CONSTRAINT inbound_sources_type_check;
ALTER TABLE inbound_sources ADD CONSTRAINT inbound_sources_type_check
    CHECK (type IN ('push', 'smtp', 'provider', 'imap'));
