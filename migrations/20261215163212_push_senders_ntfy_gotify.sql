-- Widen the push_senders kind check for the ntfy and Gotify senders,
-- whose adapters shipped in #339 without factory/API wiring.

-- +goose Up
ALTER TABLE push_senders DROP CONSTRAINT push_senders_kind_check;
ALTER TABLE push_senders ADD CONSTRAINT push_senders_kind_check
    CHECK (kind IN ('fcm', 'apns', 'ntfy', 'gotify'));

-- +goose Down
DELETE FROM push_senders WHERE kind IN ('ntfy', 'gotify');
ALTER TABLE push_senders DROP CONSTRAINT push_senders_kind_check;
ALTER TABLE push_senders ADD CONSTRAINT push_senders_kind_check
    CHECK (kind IN ('fcm', 'apns'));
