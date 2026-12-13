-- SendGrid outbound provider type (v0.5). A `sendgrid` provider sends
-- through SendGrid's HTTP API with its encrypted API key and receives
-- delivery events at /v1/providers/sendgrid/webhook/{id}.
-- Only the providers type check widens.

-- +goose Up
ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun', 'sendgrid', 'brevo'));

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE
    existing integer;
BEGIN
    SELECT count(*) INTO existing FROM providers WHERE type = 'sendgrid';
    IF existing > 0 THEN
        RAISE EXCEPTION 'cannot roll back sendgrid_provider_type: % sendgrid provider row(s) exist', existing;
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark'));
