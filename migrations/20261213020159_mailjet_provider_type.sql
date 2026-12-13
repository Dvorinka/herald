-- Mailjet outbound provider type (v0.5). A `mailjet` provider sends
-- through the Mailjet v3.1 HTTP API and receives delivery events at
-- /v1/providers/mailjet/webhook/{id}. Only the providers type check
-- widens.

-- +goose Up
ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun', 'sendgrid', 'brevo', 'resend', 'direct', 'scaleway', 'cloudflare', 'sesv2', 'mailjet'));

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE
    existing integer;
BEGIN
    SELECT count(*) INTO existing FROM providers WHERE type = 'mailjet';
    IF existing > 0 THEN
        RAISE EXCEPTION 'cannot roll back mailjet_provider_type: % mailjet provider row(s) exist', existing;
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun', 'sendgrid', 'brevo', 'resend', 'direct', 'scaleway', 'cloudflare', 'sesv2'));
