-- The scaleway migration (20261213001518) replaced the providers
-- type check with a list written before sesv2 landed in this chain;
-- widen it to the full set of adapter types so sesv2 inserts pass
-- once both migrations have run. Including types whose own
-- migrations sort earlier or later is harmless: the check is a
-- superset either way.

-- +goose Up
ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun', 'sendgrid', 'brevo', 'resend', 'direct', 'scaleway', 'cloudflare', 'sesv2'));

-- +goose Down
ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun', 'sendgrid', 'brevo', 'resend', 'direct', 'scaleway'));
