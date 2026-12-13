-- Cloudflare Email Service outbound provider type (v0.5). A
-- `cloudflare` provider sends through Cloudflare's Email Sending REST
-- API with its encrypted API token and account id and receives
-- delivery events at /v1/providers/cloudflare/webhook/{id}. Only the
-- providers type check widens; the list keeps every provider type
-- merged so far (ses, smtp, postmark, mailgun, sendgrid, brevo,
-- resend, direct, scaleway) plus cloudflare.

-- +goose Up
ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun', 'sendgrid', 'brevo', 'resend', 'direct', 'scaleway', 'cloudflare'));

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE
    existing integer;
BEGIN
    SELECT count(*) INTO existing FROM providers WHERE type = 'cloudflare';
    IF existing > 0 THEN
        RAISE EXCEPTION 'cannot roll back cloudflare_provider_type: % cloudflare provider row(s) exist', existing;
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun', 'sendgrid', 'brevo', 'resend', 'direct', 'scaleway'));
