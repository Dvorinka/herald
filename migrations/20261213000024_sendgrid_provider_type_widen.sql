-- The brevo migration (20261212222450) replaced the providers type
-- check with a list written before sendgrid landed in this chain;
-- widen it to the full merged set so sendgrid inserts pass. The
-- direct migration (20261212223638, on its own branch) includes
-- sendgrid too, so the final check is the same either way.

-- +goose Up
ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun', 'sendgrid', 'brevo', 'direct'));

-- +goose Down
ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun', 'brevo'));
