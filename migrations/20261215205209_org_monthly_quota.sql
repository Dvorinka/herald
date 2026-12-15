-- Per-organization monthly live-message quota (0 = unlimited).
-- Enforced at send acceptance (API + SMTP submission) against the
-- count of live-mode emails created this calendar month across the
-- organization's projects. Soft enforcement: the check and the
-- insert are not atomic, so concurrent sends can overshoot slightly.

-- +goose Up
ALTER TABLE organizations ADD COLUMN monthly_message_limit integer NOT NULL DEFAULT 0 CHECK (monthly_message_limit >= 0);

-- +goose Down
ALTER TABLE organizations DROP COLUMN monthly_message_limit;
