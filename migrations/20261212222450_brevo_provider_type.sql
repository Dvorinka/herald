-- Brevo outbound provider type (v0.5). A `brevo` provider sends
-- through Brevo's transactional HTTP API with its encrypted API key
-- and receives delivery events at /v1/providers/brevo/webhook/{id}.
-- Only the providers type check widens.

-- +goose Up
ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun', 'brevo'));

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE
    existing integer;
BEGIN
    SELECT count(*) INTO existing FROM providers WHERE type = 'brevo';
    IF existing > 0 THEN
        RAISE EXCEPTION 'cannot roll back brevo_provider_type: % brevo provider row(s) exist', existing;
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun'));
