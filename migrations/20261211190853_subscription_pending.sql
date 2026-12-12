-- Double opt-in: a subscription row may sit in 'pending' until the contact
-- confirms via the emailed link.

-- +goose Up
ALTER TABLE subscriptions DROP CONSTRAINT subscriptions_status_check;
ALTER TABLE subscriptions ADD CONSTRAINT subscriptions_status_check
    CHECK (status IN ('subscribed', 'unsubscribed', 'pending'));

-- +goose Down
DELETE FROM subscriptions WHERE status = 'pending';
ALTER TABLE subscriptions DROP CONSTRAINT subscriptions_status_check;
ALTER TABLE subscriptions ADD CONSTRAINT subscriptions_status_check
    CHECK (status IN ('subscribed', 'unsubscribed'));
