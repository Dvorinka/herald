-- +goose Up
-- SMS replies + MMS: media_urls on outbound and inbound SMS.
-- Outbound media_urls are http(s) attachment URLs handed to the provider
-- at send time (Twilio MediaUrl params; the http adapter's JSON payload).
-- Inbound media_urls come from the Twilio MO webhook (NumMedia /
-- MediaUrl0..n); Android agent MMS reception is out of scope for now.
ALTER TABLE sms_messages ADD COLUMN media_urls text[] NOT NULL DEFAULT '{}'::text[];
ALTER TABLE sms_inbound_messages ADD COLUMN media_urls text[] NOT NULL DEFAULT '{}'::text[];

-- +goose Down
ALTER TABLE sms_inbound_messages DROP COLUMN media_urls;
ALTER TABLE sms_messages DROP COLUMN media_urls;
