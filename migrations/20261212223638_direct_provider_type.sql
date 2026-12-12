-- Direct outbound provider type (v0.5). A `direct` provider delivers
-- over port 25 to each recipient domain's MX hosts itself; it stores
-- no credentials (the row's optional helo column is its EHLO name).
-- Only the providers type check widens.

-- +goose Up
ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun', 'sendgrid', 'brevo', 'direct'));

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE
    existing integer;
BEGIN
    SELECT count(*) INTO existing FROM providers WHERE type = 'direct';
    IF existing > 0 THEN
        RAISE EXCEPTION 'cannot roll back direct_provider_type: % direct provider row(s) exist', existing;
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun'));
