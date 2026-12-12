-- The retention sweeper (20261210225300) indexed inbound rows by raw IS NOT
-- NULL, written before object storage existed (20261210231612). In s3 mode
-- raw is already NULL and the body lives behind blob_key, so those rows
-- missed the partial index. Widen the predicate to cover both homes; the
-- sweeper's UPDATE already matches either column.

-- +goose Up
DROP INDEX inbound_retention;
CREATE INDEX inbound_retention ON inbound_messages (project_id, received_at) WHERE raw IS NOT NULL OR blob_key IS NOT NULL;

-- +goose Down
DROP INDEX inbound_retention;
CREATE INDEX inbound_retention ON inbound_messages (project_id, received_at) WHERE raw IS NOT NULL;
