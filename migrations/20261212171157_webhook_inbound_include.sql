-- Per-endpoint inbound payload enrichment requested on inbound.* deliveries.
-- Empty (the default) keeps the legacy payload byte-for-byte.

-- +goose Up
ALTER TABLE webhook_endpoints
    ADD COLUMN inbound_include text[] NOT NULL DEFAULT '{}'
    CHECK (inbound_include <@ ARRAY['raw', 'parsed', 'attachments']::text[]);

-- +goose Down
ALTER TABLE webhook_endpoints DROP COLUMN inbound_include;
