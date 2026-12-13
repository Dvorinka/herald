-- +goose Up
-- Source IP of the request that performed the action an event records.
-- Snapshotted at insert time like the actor ids (20261211122101); NULL for
-- system events and rows stored before this column existed. The peer IP
-- herald accepted the connection from (RemoteAddr), never a forwarded
-- header: behind a proxy it names the proxy, matching session provenance.
ALTER TABLE events ADD COLUMN actor_ip text;

-- +goose Down
ALTER TABLE events DROP COLUMN IF EXISTS actor_ip;
