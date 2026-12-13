-- SES v2 outbound provider type (v0.5). A `sesv2` provider sends
-- through the SES v2 HTTP API (SigV4-signed, raw MIME) instead of
-- the SES SMTP interface the `ses` type uses. Delivery events flow
-- through the existing SES SNS feedback route (/feedback/ses),
-- keyed by the SES MessageId both send paths return. Only the
-- providers type check widens.

-- +goose Up
ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun', 'sendgrid', 'brevo', 'direct', 'sesv2'));

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE
    existing integer;
BEGIN
    SELECT count(*) INTO existing FROM providers WHERE type = 'sesv2';
    IF existing > 0 THEN
        RAISE EXCEPTION 'cannot roll back sesv2_provider_type: % sesv2 provider row(s) exist', existing;
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun', 'sendgrid', 'brevo', 'direct'));
