-- Widen the providers type check to the full merged set plus
-- sparkpost, mirroring the union widened by the sesv2 migration
-- (20261213014203) which predates this adapter. Including types
-- whose own migrations sort earlier or later is harmless: the
-- check is a superset either way.

-- +goose Up
ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun', 'sendgrid', 'brevo', 'resend', 'direct', 'scaleway', 'cloudflare', 'sesv2', 'mailjet', 'sparkpost'));

-- +goose Down
ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun', 'sendgrid', 'brevo', 'resend', 'direct', 'scaleway', 'cloudflare', 'sesv2', 'mailjet'));
