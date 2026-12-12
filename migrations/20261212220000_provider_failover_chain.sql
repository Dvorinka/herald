-- Ordered provider failover chain per domain (ROADMAP §4.3, v0.5). The chain
-- lists provider row ids in delivery order, first entry primary; an empty
-- chain keeps the legacy behavior (provider_id, else the project default,
-- else the instance provider). At most five entries, so one outbox claim
-- makes at most five handoffs. When the API sets a chain it also mirrors the
-- first entry into provider_id, so existing single-provider reads keep
-- naming the primary.

-- +goose Up
ALTER TABLE domains ADD COLUMN provider_chain text[] NOT NULL DEFAULT '{}'
    CHECK (cardinality(provider_chain) <= 5);

-- +goose Down
ALTER TABLE domains DROP COLUMN provider_chain;
