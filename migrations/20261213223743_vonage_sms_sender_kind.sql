-- +goose Up
-- Vonage joins the SMS sender kinds (twilio | http | android | sns | vonage).
-- Additive: existing rows keep their kind; vonage rows are new.
ALTER TABLE sms_senders DROP CONSTRAINT IF EXISTS sms_senders_kind_check;
ALTER TABLE sms_senders ADD CONSTRAINT sms_senders_kind_check
    CHECK (kind IN ('twilio', 'http', 'android', 'sns', 'vonage'));

-- +goose Down
DELETE FROM sms_senders WHERE kind = 'vonage';
ALTER TABLE sms_senders DROP CONSTRAINT IF EXISTS sms_senders_kind_check;
ALTER TABLE sms_senders ADD CONSTRAINT sms_senders_kind_check
    CHECK (kind IN ('twilio', 'http', 'android', 'sns'));
