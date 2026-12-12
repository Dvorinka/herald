-- Inbound routing rules (v0.4): ordered, first-match rules evaluated at
-- ingest after parse. Actions are webhook (one endpoint), store (no
-- webhook fan-out) and drop (status dropped, no inbound.received).
-- route_rule_id on inbound_messages records the rule that matched.

-- +goose Up
CREATE TABLE inbound_routes (
    id            text PRIMARY KEY,           -- inr_...
    project_id    text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    position      integer NOT NULL,
    enabled       boolean NOT NULL DEFAULT true,
    name          text NOT NULL,
    conditions    jsonb NOT NULL DEFAULT '{}',
    action        text NOT NULL CHECK (action IN ('webhook', 'store', 'drop')),
    action_config jsonb NOT NULL DEFAULT '{}',
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX inbound_routes_project_order
    ON inbound_routes (project_id, position, created_at, id);

ALTER TABLE inbound_messages
    ADD COLUMN route_rule_id text REFERENCES inbound_routes (id) ON DELETE SET NULL;

ALTER TABLE inbound_messages DROP CONSTRAINT inbound_messages_status_check;
ALTER TABLE inbound_messages ADD CONSTRAINT inbound_messages_status_check
    CHECK (status IN ('received', 'parsed', 'failed', 'duplicate', 'dropped'));

-- +goose Down
UPDATE inbound_messages SET status = 'parsed' WHERE status = 'dropped';

ALTER TABLE inbound_messages DROP CONSTRAINT inbound_messages_status_check;
ALTER TABLE inbound_messages ADD CONSTRAINT inbound_messages_status_check
    CHECK (status IN ('received', 'parsed', 'failed', 'duplicate'));

ALTER TABLE inbound_messages DROP COLUMN route_rule_id;

DROP TABLE inbound_routes;
