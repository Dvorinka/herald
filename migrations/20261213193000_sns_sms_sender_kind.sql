-- +goose Up
-- AWS SNS joins the SMS sender kinds (twilio | http | android | sns).
-- Additive: existing rows keep their kind; sns rows are new.
ALTER TABLE sms_senders DROP CONSTRAINT IF EXISTS sms_senders_kind_check;
ALTER TABLE sms_senders ADD CONSTRAINT sms_senders_kind_check
    CHECK (kind IN ('twilio', 'http', 'android', 'sns'));

-- +goose Down
DELETE FROM sms_senders WHERE kind = 'sns';
ALTER TABLE sms_senders DROP CONSTRAINT IF EXISTS sms_senders_kind_check;
ALTER TABLE sms_senders ADD CONSTRAINT sms_senders_kind_check
    CHECK (kind IN ('twilio', 'http', 'android'));
