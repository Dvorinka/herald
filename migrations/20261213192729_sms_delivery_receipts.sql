-- +goose Up
-- Provider delivery receipts (Twilio status callbacks): when Twilio
-- reports a message delivered, delivered_at stamps the transition.
-- The 'delivered' status itself already exists in the sms_messages
-- check constraint from the sms_channel migration.
ALTER TABLE sms_messages ADD COLUMN delivered_at timestamptz;

-- +goose Down
ALTER TABLE sms_messages DROP COLUMN delivered_at;
