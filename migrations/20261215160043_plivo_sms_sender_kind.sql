-- +goose Up
-- Plivo joins the SMS sender kinds (twilio | http | android | sns |
-- vonage | plivo). The Plivo adapter shipped in #339 without factory
-- or API wiring; this migration admits plivo sender rows.
ALTER TABLE sms_senders DROP CONSTRAINT IF EXISTS sms_senders_kind_check;
ALTER TABLE sms_senders ADD CONSTRAINT sms_senders_kind_check
    CHECK (kind IN ('twilio', 'http', 'android', 'sns', 'vonage', 'plivo'));

-- +goose Down
DELETE FROM sms_senders WHERE kind = 'plivo';
ALTER TABLE sms_senders DROP CONSTRAINT IF EXISTS sms_senders_kind_check;
ALTER TABLE sms_senders ADD CONSTRAINT sms_senders_kind_check
    CHECK (kind IN ('twilio', 'http', 'android', 'sns', 'vonage'));
