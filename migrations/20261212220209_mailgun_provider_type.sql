-- Mailgun outbound provider type (v0.5). A `mailgun` provider sends
-- through Mailgun's HTTP API with its encrypted API key and receives
-- delivery events at /v1/providers/mailgun/webhook/{id}.
-- Only the providers type check widens.

-- +goose Up
ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun'));

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE
    existing integer;
BEGIN
    SELECT count(*) INTO existing FROM providers WHERE type = 'mailgun';
    IF existing > 0 THEN
        RAISE EXCEPTION 'cannot roll back mailgun_provider_type: % mailgun provider row(s) exist', existing;
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark'));
