-- +goose Up
-- Monthly RANGE partitioning of events by created_at (ROADMAP v0.5:
-- "Events table partitioning + aggregate rollups for fast dashboards";
-- rollups shipped in 20261213011219). The blocker named there was
-- webhook_deliveries' FK to events(id): a partitioned PK must include the
-- partition key, so events moves to PK (id, created_at) and the FK becomes
-- a plain index on webhook_deliveries.event_id. Referential integrity is
-- kept by construction (deliveries are only created for a persisted event)
-- and by the cascade-shaped deletes in retention paths; an orphaned
-- delivery row is inert (its fan-out reads the denormalized event_type).
-- A DEFAULT partition catches out-of-range writes; the retention sweeper
-- (store.EnsureEventPartitions) creates the current and next months so
-- the default stays empty in normal operation.
ALTER TABLE webhook_deliveries DROP CONSTRAINT IF EXISTS webhook_deliveries_event_id_fkey;
CREATE INDEX webhook_deliveries_event ON webhook_deliveries (event_id);

CREATE SEQUENCE IF NOT EXISTS events_seq;

CREATE TABLE events_new (
    id           text NOT NULL,
    project_id   text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    type         text NOT NULL,
    subject_type text NOT NULL,
    subject_id   text NOT NULL,
    data         jsonb NOT NULL DEFAULT '{}',
    created_at   timestamptz NOT NULL DEFAULT now(),
    seq          bigint NOT NULL DEFAULT nextval('events_seq'),
    actor_api_key_id text REFERENCES api_keys (id) ON DELETE SET NULL,
    actor_user_id    text REFERENCES users (id) ON DELETE SET NULL,
    PRIMARY KEY (id, created_at)
) PARTITION BY RANGE (created_at);

-- +goose StatementBegin
DO $$
DECLARE
    m date;
    lo date;
BEGIN
    SELECT COALESCE(date_trunc('month', min(created_at))::date,
                    date_trunc('month', now())::date) INTO lo FROM events;
    FOR m IN
        SELECT generate_series(lo, date_trunc('month', now())::date + interval '2 months', interval '1 month')::date
    LOOP
        EXECUTE format(
            'CREATE TABLE %I PARTITION OF events_new FOR VALUES FROM (%L) TO (%L)',
            'events_' || to_char(m, 'YYYY_MM'), m, (m + interval '1 month')::date);
    END LOOP;
END $$;
-- +goose StatementEnd
CREATE TABLE events_default PARTITION OF events_new DEFAULT;

INSERT INTO events_new (id, project_id, type, subject_type, subject_id, data, created_at, seq, actor_api_key_id, actor_user_id)
SELECT id, project_id, type, subject_type, subject_id, data, created_at, seq, actor_api_key_id, actor_user_id FROM events;

SELECT setval('events_seq', COALESCE((SELECT max(seq) FROM events_new), 1),
              (SELECT max(seq) FROM events_new) IS NOT NULL);

-- seq moves from a per-table IDENTITY (partitioned tables get one sequence
-- per partition, which would duplicate seq across months) to one shared
-- sequence: GENERATED ALWAYS also forbids the explicit copy below.
-- Unique must include the partition key on a partitioned table; the shared
-- sequence keeps (project_id, seq, created_at) unique in practice.
DROP TABLE events;
ALTER TABLE events_new RENAME TO events;
CREATE UNIQUE INDEX events_project_seq ON events (project_id, seq, created_at);
CREATE INDEX events_subject ON events (subject_id, created_at);
CREATE INDEX events_subject_seq ON events (subject_id, seq);

-- +goose Down
CREATE TABLE events_old (
    id           text PRIMARY KEY,
    project_id   text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    type         text NOT NULL,
    subject_type text NOT NULL,
    subject_id   text NOT NULL,
    data         jsonb NOT NULL DEFAULT '{}',
    created_at   timestamptz NOT NULL DEFAULT now(),
    seq          bigint NOT NULL DEFAULT nextval('events_seq'),
    actor_api_key_id text REFERENCES api_keys (id) ON DELETE SET NULL,
    actor_user_id    text REFERENCES users (id) ON DELETE SET NULL
);

INSERT INTO events_old (id, project_id, type, subject_type, subject_id, data, created_at, seq, actor_api_key_id, actor_user_id)
SELECT id, project_id, type, subject_type, subject_id, data, created_at, seq, actor_api_key_id, actor_user_id FROM events;

SELECT setval('events_seq', COALESCE((SELECT max(seq) FROM events_old), 1),
              (SELECT max(seq) FROM events_old) IS NOT NULL);

DROP TABLE events;
ALTER TABLE events_old RENAME TO events;
CREATE UNIQUE INDEX events_project_seq ON events (project_id, seq);
CREATE INDEX events_subject ON events (subject_id, created_at);
CREATE INDEX events_subject_seq ON events (subject_id, seq);

-- Deliveries for events a rollback cannot restore (none in normal use)
-- would block the FK; they fan out from denormalized data and carry no
-- event payload, so dropping them on downgrade loses only delivery logs.
DELETE FROM webhook_deliveries d WHERE NOT EXISTS (SELECT 1 FROM events e WHERE e.id = d.event_id);
ALTER TABLE webhook_deliveries
    ADD CONSTRAINT webhook_deliveries_event_id_fkey
    FOREIGN KEY (event_id) REFERENCES events (id) ON DELETE CASCADE;
DROP INDEX webhook_deliveries_event;
