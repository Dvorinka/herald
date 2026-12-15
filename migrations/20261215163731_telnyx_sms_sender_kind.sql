-- +goose Up
-- Telnyx joins the SMS sender kinds (twilio | http | android | sns |
-- vonage | plivo | telnyx). The Telnyx adapter shipped in #339
-- without factory/API wiring; the wiring PR adds both (plivo landed
-- in the same stack, so the up-list is the full superset).
ALTER TABLE sms_senders DROP CONSTRAINT IF EXISTS sms_senders_kind_check;
ALTER TABLE sms_senders ADD CONSTRAINT sms_senders_kind_check
    CHECK (kind IN ('twilio', 'http', 'android', 'sns', 'vonage', 'plivo', 'telnyx'));

-- +goose Down
DELETE FROM sms_senders WHERE kind = 'telnyx';
ALTER TABLE sms_senders DROP CONSTRAINT IF EXISTS sms_senders_kind_check;
ALTER TABLE sms_senders ADD CONSTRAINT sms_senders_kind_check
    CHECK (kind IN ('twilio', 'http', 'android', 'sns', 'vonage', 'plivo'));
