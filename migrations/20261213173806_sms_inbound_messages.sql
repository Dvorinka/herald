-- +goose Up
-- Inbound SMS: messages received on a sender (Twilio webhook or an Android
-- device report). Keyword processing happens in the same transaction as the
-- insert (see store.RecordSMSInbound): a first-token opt-out keyword creates
-- or reactivates an sms suppression for the sender number, an opt-in keyword
-- removes it, anything else is stored only with action 'ignored'.
-- sender_id SET NULL on sender delete: deleting a sender is already refused
-- while outbound messages are active, but inbound history must survive the
-- sender row going away (the row then shows no sender). suppression_id is a
-- plain reference (no FK) so history survives the suppression being lifted
-- or deleted; it names the suppression the opt-out created/reactivated.
CREATE TABLE sms_inbound_messages (
    id                  text PRIMARY KEY,                 -- smsin_...
    project_id          text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    sender_id           text REFERENCES sms_senders (id) ON DELETE SET NULL,
    from_number         text NOT NULL,                    -- normalized E.164 when possible, else the raw originator string
    to_number           text,                             -- the number/SIM that received it; NULL when unknown
    body                text NOT NULL,
    keyword             text,                             -- normalized matched keyword (upper case) or NULL
    action              text NOT NULL DEFAULT 'ignored'
                        CHECK (action IN ('opt_out', 'opt_in', 'ignored')),
    suppression_id      text,
    provider_message_id text,                             -- provider MO id (Twilio MessageSid) or device report id
    received_at         timestamptz NOT NULL DEFAULT now(),
    created_at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sms_inbound_project ON sms_inbound_messages (project_id, created_at DESC);
CREATE INDEX sms_inbound_sender ON sms_inbound_messages (project_id, sender_id, created_at DESC);
CREATE INDEX sms_inbound_from ON sms_inbound_messages (project_id, from_number);

-- +goose Down
DROP TABLE sms_inbound_messages;
