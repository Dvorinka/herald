-- Scaleway TEM outbound provider type (v0.5). A `scaleway` provider
-- sends through the Scaleway Transactional Email HTTP API and
-- receives delivery events at /v1/providers/scaleway/webhook/{id}.
-- Only the providers type check widens.

-- +goose Up
ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun', 'sendgrid', 'brevo', 'resend', 'direct', 'scaleway'));

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE
    existing integer;
BEGIN
    SELECT count(*) INTO existing FROM providers WHERE type = 'scaleway';
    IF existing > 0 THEN
        RAISE EXCEPTION 'cannot roll back scaleway_provider_type: % scaleway provider row(s) exist', existing;
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun', 'sendgrid', 'brevo', 'resend', 'direct'));
